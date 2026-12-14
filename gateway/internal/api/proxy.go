package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/chan-mai/sandbox/gateway/internal/apierr"
	"github.com/chan-mai/sandbox/gateway/internal/cluster"
)

// URLは付与スコープ分のみ
type accessResponse struct {
	Token      string    `json:"token"`
	ExpiresAt  time.Time `json:"expires_at"`
	Scopes     []string  `json:"scopes"`
	DesktopURL string    `json:"desktop_url,omitempty"`
	CDPURL     string    `json:"cdp_url,omitempty"`
	AgentURL   string    `json:"agent_url,omitempty"`
}

func (s *Server) createAccess(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.writeAccess(w, r, admin)
	}
}

func (s *Server) writeAccess(w http.ResponseWriter, r *http.Request, admin bool) {
	id := r.PathValue("id")
	if _, ok := s.lookupVM(w, r, admin, false); !ok {
		return
	}
	ttl, ok := s.accessTTL(w, r)
	if !ok {
		return
	}
	scope, err := ParseScopes(r.URL.Query().Get("scopes"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody(err.Error()))
		return
	}
	token, exp := s.auth.IssueAccess(id, scope, ttl, time.Now())
	base := scheme(r, "http") + "://" + r.Host + vmPrefix(id)
	res := accessResponse{Token: token, ExpiresAt: exp.UTC(), Scopes: scope.Names()}
	if scope&ScopeDesktop != 0 {
		proto, host := s.publicOrigin(r)
		res.DesktopURL = proto + "://" + host + vmPrefix(id) + "desktop/?" + url.Values{accessQueryParam: {token}}.Encode()
	}
	// クライアントが末尾へパス連結, トークンはヘッダで送信
	if scope&ScopeCDP != 0 {
		res.CDPURL = base + "cdp"
	}
	if scope&ScopeAgent != 0 {
		res.AgentURL = base + "agent"
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) accessTTL(w http.ResponseWriter, r *http.Request) (time.Duration, bool) {
	v := r.URL.Query().Get("ttl")
	if v == "" {
		return defaultAccessTTL, true
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 || d > maxAccessTTL {
		writeJSON(w, http.StatusBadRequest, errorBody("ttl must be a duration between 0 and "+maxAccessTTL.String()))
		return 0, false
	}
	return d, true
}

func vmPrefix(id string) string { return "/vms/" + id + "/" }

// TLS終端したリバースプロキシ経由を含む, 先頭のプロキシの値を使用
func secureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

func scheme(r *http.Request, plain string) string {
	if secureRequest(r) {
		return plain + "s"
	}
	return plain
}

// fromQuery: クエリ認証, Cookie発行対象
func (s *Server) authorizeVM(r *http.Request, id string) (scope Scope, fromQuery bool) {
	if t := bearer(r); t != "" {
		return s.auth.verifyAccess(id, t, time.Now()), false
	}
	if t := r.URL.Query().Get(accessQueryParam); t != "" {
		return s.auth.verifyAccess(id, t, time.Now()), true
	}
	if c, err := r.Cookie(accessCookie); err == nil {
		return s.auth.verifyAccess(id, c.Value, time.Now()), false
	}
	return 0, false
}

// 認可失敗時はエラー応答済み
func authorized(w http.ResponseWriter, granted, need Scope) bool {
	switch {
	case granted == 0:
		writeJSON(w, http.StatusUnauthorized, errorBody("missing or invalid access token"))
		return false
	case granted&need == 0:
		writeJSON(w, http.StatusForbidden, errorBody("access token lacks "+need.Names()[0]+" scope"))
		return false
	}
	return true
}

func (s *Server) proxyVM(name string, scope Scope, port int) http.HandlerFunc {
	cdp := port == CDPPort
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		granted, fromQuery := s.authorizeVM(r, id)
		if !authorized(w, granted, scope) {
			return
		}
		token := r.URL.Query().Get(accessQueryParam)
		if fromQuery {
			// 相対パスのアセット, WebSocket要求の認証用, スコープ別のパス
			http.SetCookie(w, &http.Cookie{
				Name:     accessCookie,
				Value:    token,
				Path:     vmPrefix(id) + name,
				HttpOnly: true,
				Secure:   secureRequest(r),
				SameSite: http.SameSiteLaxMode,
			})
		}
		prefix := vmPrefix(id) + name
		rp := &httputil.ReverseProxy{
			Rewrite: func(pr *httputil.ProxyRequest) {
				out := pr.Out
				out.URL.Scheme = "http"
				out.URL.Host = "localhost"
				// SelkiesのOrigin, Host一致検査で同一オリジン限定
				out.Host = pr.In.Host
				out.URL.Path = "/" + strings.TrimPrefix(strings.TrimPrefix(pr.In.URL.Path, prefix), "/")
				out.URL.RawPath = ""
				q := out.URL.Query()
				q.Del(accessQueryParam)
				out.URL.RawQuery = q.Encode()
				out.Header.Del("Authorization")
				stripCookie(out.Header, accessCookie)
				if cdp {
					// CDPのHost検査: localhost, IPアドレスのみ許可
					out.Host = "localhost"
					// remote-allow-origins未設定時のWebSocket拒否回避
					out.Header.Del("Origin")
				}
			},
			Transport:    s.guestTransport(id, dialVsock, port),
			ErrorHandler: s.proxyError(id, port, "guest service unavailable"),
		}
		if cdp {
			wsBase := scheme(r, "ws") + "://" + r.Host + prefix
			rp.ModifyResponse = func(resp *http.Response) error {
				if !strings.HasPrefix(resp.Request.URL.Path, "/json") {
					return nil
				}
				return rewriteCDPTargets(resp, wsBase, token, fromQuery)
			}
		}
		rp.ServeHTTP(w, r)
	}
}

// VMとのTCP接続はorchestratorのCONNECTで作成
func (s *Server) guestTransport(id, transport string, port int) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return s.b.DialVM(ctx, id, transport, port)
		},
		DisableKeepAlives: true,
	}
}

// orchestratorの503等は状態を維持して応答
func (s *Server) proxyError(id string, port int, msg string) func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		var se *cluster.StatusError
		if errors.As(err, &se) || errors.Is(err, apierr.ErrNotFound) || errors.Is(err, apierr.ErrUnavailable) {
			s.writeError(w, err)
			return
		}
		s.log.Warn("proxy to guest failed", "vm", id, "port", port, "err", err)
		writeJSON(w, http.StatusBadGateway, errorBody(msg))
	}
}

func stripCookie(h http.Header, name string) {
	var keep []string
	for _, line := range h.Values("Cookie") {
		for _, part := range strings.Split(line, ";") {
			if k, _, _ := strings.Cut(strings.TrimSpace(part), "="); k != name && strings.TrimSpace(part) != "" {
				keep = append(keep, strings.TrimSpace(part))
			}
		}
	}
	h.Del("Cookie")
	if len(keep) > 0 {
		h.Set("Cookie", strings.Join(keep, "; "))
	}
}

func rewriteCDPTargets(resp *http.Response, wsBase, token string, withToken bool) error {
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return err
	}
	var v any
	if json.Unmarshal(body, &v) == nil {
		rewriteTargets(v, wsBase, token, withToken)
		if b, err := json.Marshal(v); err == nil {
			body = b
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	return nil
}

func rewriteTargets(v any, wsBase, token string, withToken bool) {
	switch t := v.(type) {
	case []any:
		for _, e := range t {
			rewriteTargets(e, wsBase, token, withToken)
		}
	case map[string]any:
		if s, ok := t["webSocketDebuggerUrl"].(string); ok {
			if u, err := url.Parse(s); err == nil {
				nu := wsBase + u.Path
				if withToken {
					nu += "?" + url.Values{accessQueryParam: {token}}.Encode()
				}
				t["webSocketDebuggerUrl"] = nu
			}
		}
		// ゲスト内アドレス参照, 外部から利用不可
		delete(t, "devtoolsFrontendUrl")
		delete(t, "devtoolsFrontendUrlCompat")
	}
}
