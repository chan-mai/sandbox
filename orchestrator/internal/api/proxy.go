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

	"github.com/chan-mai/sandbox-image/orchestrator/internal/sandbox"
)

type accessResponse struct {
	Token      string    `json:"token"`
	ExpiresAt  time.Time `json:"expires_at"`
	DesktopURL string    `json:"desktop_url"`
	CDPURL     string    `json:"cdp_url"`
	AgentURL   string    `json:"agent_url"`
}

func (s *Server) createAccess(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.m.Get(r.Context(), id, false); err != nil {
		s.writeError(w, err)
		return
	}
	ttl, ok := s.accessTTL(w, r)
	if !ok {
		return
	}
	token, exp := s.auth.IssueAccess(id, ttl, time.Now())
	base := scheme(r, "http") + "://" + r.Host + vmPrefix(id)
	q := url.Values{accessQueryParam: {token}}.Encode()
	writeJSON(w, http.StatusCreated, accessResponse{
		Token:      token,
		ExpiresAt:  exp.UTC(),
		DesktopURL: base + "desktop/?" + q,
		// クライアントが末尾へパス連結, トークンはヘッダで送信
		CDPURL:   base + "cdp",
		AgentURL: base + "agent",
	})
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

func scheme(r *http.Request, plain string) string {
	if r.TLS != nil {
		return plain + "s"
	}
	return plain
}

// fromQuery: クエリ認証, Cookie発行対象
func (s *Server) authorizeVM(r *http.Request, id string) (ok, fromQuery bool) {
	if t := bearer(r); t != "" {
		return s.auth.isAPIToken(t) || s.auth.verifyAccess(id, t, time.Now()), false
	}
	if t := r.URL.Query().Get(accessQueryParam); t != "" {
		return s.auth.verifyAccess(id, t, time.Now()), true
	}
	if c, err := r.Cookie(accessCookie); err == nil {
		return s.auth.verifyAccess(id, c.Value, time.Now()), false
	}
	return false, false
}

func (s *Server) proxyVM(name string, port uint32) http.HandlerFunc {
	cdp := port == sandbox.CDPPort
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		ok, fromQuery := s.authorizeVM(r, id)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, errorBody("missing or invalid access token"))
			return
		}
		release, err := s.m.TrackConnection(id)
		if err != nil {
			s.writeError(w, err)
			return
		}
		defer release()
		uds, err := s.m.EnsureRunning(r.Context(), id)
		if errors.Is(err, context.DeadlineExceeded) && r.Context().Err() == nil {
			w.Header().Set("Retry-After", "5")
			writeJSON(w, http.StatusServiceUnavailable, errorBody("vm is starting, retry later"))
			return
		}
		if err != nil {
			s.writeError(w, err)
			return
		}
		token := r.URL.Query().Get(accessQueryParam)
		if fromQuery {
			// 相対パスのアセット, WebSocket要求の認証用
			http.SetCookie(w, &http.Cookie{
				Name:     accessCookie,
				Value:    token,
				Path:     vmPrefix(id),
				HttpOnly: true,
				Secure:   r.TLS != nil,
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
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return sandbox.DialVsock(ctx, uds, port)
				},
				DisableKeepAlives: true,
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				s.log.Warn("proxy to guest failed", "vm", id, "port", port, "err", err)
				writeJSON(w, http.StatusBadGateway, errorBody("guest service unavailable"))
			},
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
