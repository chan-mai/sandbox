package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/chan-mai/sandbox/orchestrator/internal/sandbox"
)

// p<ポート>-<VM ID>.<プレビュー用ドメイン>
var previewLabel = regexp.MustCompile(`^p([0-9]{1,5})-(vm-[0-9a-f]{8})$`)

type portAccessResponse struct {
	URL       string    `json:"url"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

func parsePort(v string) (int, bool) {
	p, err := strconv.Atoi(v)
	return p, err == nil && p >= 1 && p <= 65535
}

func (s *Server) previewTarget(host string) (id string, port int, ok bool) {
	if s.previewDomain == "" {
		return "", 0, false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	label, ok := strings.CutSuffix(strings.ToLower(host), "."+s.previewDomain)
	if !ok {
		return "", 0, false
	}
	mt := previewLabel.FindStringSubmatch(label)
	if mt == nil {
		return "", 0, false
	}
	port, ok = parsePort(mt[1])
	return mt[2], port, ok
}

func (s *Server) createPortAccess(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.writePortAccess(w, r, admin)
	}
}

func (s *Server) writePortAccess(w http.ResponseWriter, r *http.Request, admin bool) {
	if s.previewDomain == "" {
		writeJSON(w, http.StatusNotFound, errorBody("port preview is disabled, set -preview-domain"))
		return
	}
	id := r.PathValue("id")
	port, ok := parsePort(r.PathValue("port"))
	if !ok {
		writeJSON(w, http.StatusBadRequest, errorBody("port must be between 1 and 65535"))
		return
	}
	if _, ok := s.lookupVM(w, r, admin, false); !ok {
		return
	}
	ttl, ok := s.accessTTL(w, r)
	if !ok {
		return
	}
	token, exp := s.auth.IssueAccess(id, ScopePreview, ttl, time.Now())
	host := "p" + strconv.Itoa(port) + "-" + id + "." + s.previewDomain
	if _, p, err := net.SplitHostPort(r.Host); err == nil {
		host = net.JoinHostPort(host, p)
	}
	q := url.Values{accessQueryParam: {token}}.Encode()
	writeJSON(w, http.StatusCreated, portAccessResponse{
		URL:       scheme(r, "http") + "://" + host + "/?" + q,
		Token:     token,
		ExpiresAt: exp.UTC(),
	})
}

// Authorizationはゲスト内アプリ用に保持, 認証はクエリとCookieのみ
func (s *Server) proxyPreview(w http.ResponseWriter, r *http.Request, id string, port int) {
	token := r.URL.Query().Get(accessQueryParam)
	granted := s.auth.verifyAccess(id, token, time.Now())
	if granted&ScopePreview == 0 {
		token = ""
		if c, err := r.Cookie(accessCookie); err == nil {
			granted = s.auth.verifyAccess(id, c.Value, time.Now())
		}
	}
	if !authorized(w, granted, ScopePreview) {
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
	if token != "" {
		// プレビュー用ホスト限定のCookie
		http.SetCookie(w, &http.Cookie{
			Name:     accessCookie,
			Value:    token,
			Path:     "/",
			HttpOnly: true,
			Secure:   r.TLS != nil,
			SameSite: http.SameSiteLaxMode,
		})
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			out := pr.Out
			out.URL.Scheme = "http"
			out.URL.Host = "localhost"
			out.Host = pr.In.Host
			q := out.URL.Query()
			q.Del(accessQueryParam)
			out.URL.RawQuery = q.Encode()
			stripCookie(out.Header, accessCookie)
			pr.SetXForwarded()
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return sandbox.DialGuestTCP(ctx, uds, port)
			},
			DisableKeepAlives: true,
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			s.log.Warn("preview proxy failed", "vm", id, "port", port, "err", err)
			writeJSON(w, http.StatusBadGateway, errorBody("guest port "+strconv.Itoa(port)+" unavailable"))
		},
	}
	rp.ServeHTTP(w, r)
}
