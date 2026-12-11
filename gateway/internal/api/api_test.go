package api

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func newAuth(t *testing.T) (*Auth, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "access-key")
	a, err := LoadAuth(p)
	if err != nil {
		t.Fatal(err)
	}
	return a, p
}

func TestLoadAuthGeneratesPrivateKeyOnce(t *testing.T) {
	a, p := newAuth(t)
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("token file mode = %v", fi.Mode().Perm())
	}
	b, err := LoadAuth(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(a.accessKey) != string(b.accessKey) {
		t.Error("key changed on reload")
	}
	short := filepath.Join(t.TempDir(), "short")
	os.WriteFile(short, []byte("abc\n"), 0o600)
	if _, err := LoadAuth(short); err == nil {
		t.Error("expected error for short key")
	}
}

func TestAccessTokenScopedToVMAndExpiry(t *testing.T) {
	a, _ := newAuth(t)
	now := time.Unix(1_800_000_000, 0)
	scope := ScopeDesktop | ScopeCDP
	tok, exp := a.IssueAccess("vm-00000001", scope, time.Hour, now)
	if !exp.Equal(now.Add(time.Hour)) {
		t.Errorf("exp = %v", exp)
	}
	if got := a.verifyAccess("vm-00000001", tok, now); got != scope {
		t.Errorf("scope = %v, want %v", got, scope)
	}
	if a.verifyAccess("vm-00000002", tok, now) != 0 {
		t.Error("token accepted for another vm")
	}
	if a.verifyAccess("vm-00000001", tok, exp) != 0 {
		t.Error("expired token accepted")
	}
	parts := strings.Split(tok, ".")
	if a.verifyAccess("vm-00000001", parts[0]+"0."+parts[1]+"."+parts[2], now) != 0 {
		t.Error("token with modified expiry accepted")
	}
	for _, sc := range []string{"15", "0", "16"} {
		if a.verifyAccess("vm-00000001", parts[0]+"."+sc+"."+parts[2], now) != 0 {
			t.Errorf("token with scope %s accepted", sc)
		}
	}
	if a.verifyAccess("vm-00000001", parts[0]+"."+parts[2], now) != 0 {
		t.Error("token without scope accepted")
	}
	other, _ := newAuth(t)
	if other.verifyAccess("vm-00000001", tok, now) != 0 {
		t.Error("token accepted with another access key")
	}
}

func TestParseScopes(t *testing.T) {
	cases := map[string]Scope{
		"":                          scopeAll,
		"desktop":                   ScopeDesktop,
		"cdp, agent":                ScopeCDP | ScopeAgent,
		"desktop,cdp,agent,preview": scopeAll,
		"preview,preview":           ScopePreview,
	}
	for v, want := range cases {
		got, err := ParseScopes(v)
		if err != nil || got != want {
			t.Errorf("%q: got %v %v, want %v", v, got, err, want)
		}
	}
	for _, v := range []string{"admin", "desktop,", ","} {
		if _, err := ParseScopes(v); err == nil {
			t.Errorf("%q: expected error", v)
		}
	}
	if got := (ScopeAgent | ScopeDesktop).Names(); !slices.Equal(got, []string{"desktop", "agent"}) {
		t.Errorf("Names = %v", got)
	}
}

func TestAuthorizeVMScopes(t *testing.T) {
	a, _ := newAuth(t)
	s := &Server{auth: a}
	desktop, _ := a.IssueAccess("vm-00000001", ScopeDesktop, time.Hour, time.Now())
	preview, _ := a.IssueAccess("vm-00000001", ScopePreview, time.Hour, time.Now())
	agent, _ := a.IssueAccess("vm-00000001", ScopeAgent, time.Hour, time.Now())
	cases := []struct {
		name   string
		header string
		query  string
		cookie string
		need   Scope
		want   int
	}{
		{"agent token for agent", "Bearer " + agent, "", "", ScopeAgent, http.StatusOK},
		{"desktop token for desktop", "", desktop, "", ScopeDesktop, http.StatusOK},
		{"desktop token for agent", "Bearer " + desktop, "", "", ScopeAgent, http.StatusForbidden},
		{"desktop cookie for cdp", "", "", desktop, ScopeCDP, http.StatusForbidden},
		{"preview token for agent", "", preview, "", ScopeAgent, http.StatusForbidden},
		{"invalid token", "Bearer x", "", "", ScopeAgent, http.StatusUnauthorized},
		{"no token", "", "", "", ScopeDesktop, http.StatusUnauthorized},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/vms/vm-00000001/x/?"+url.Values{accessQueryParam: {c.query}}.Encode(), nil)
		if c.query == "" {
			r.URL.RawQuery = ""
		}
		if c.header != "" {
			r.Header.Set("Authorization", c.header)
		}
		if c.cookie != "" {
			r.AddCookie(&http.Cookie{Name: accessCookie, Value: c.cookie})
		}
		w := httptest.NewRecorder()
		granted, _ := s.authorizeVM(r, "vm-00000001")
		code := http.StatusOK
		if !authorized(w, granted, c.need) {
			code = w.Code
		}
		if code != c.want {
			t.Errorf("%s: status %d, want %d", c.name, code, c.want)
		}
	}
}

func TestScheme(t *testing.T) {
	cases := []struct {
		proto string
		tls   bool
		want  string
	}{
		{"", false, "ws"},
		{"", true, "wss"},
		{"https", false, "wss"},
		{"HTTPS", false, "wss"},
		{"https, http", false, "wss"},
		{"http, https", false, "ws"},
		{"http", false, "ws"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		if c.proto != "" {
			r.Header.Set("X-Forwarded-Proto", c.proto)
		}
		if c.tls {
			r.TLS = &tls.ConnectionState{}
		}
		if got := scheme(r, "ws"); got != c.want {
			t.Errorf("proto %q tls %v: %s, want %s", c.proto, c.tls, got, c.want)
		}
	}
}

func TestStripCookie(t *testing.T) {
	h := http.Header{}
	h.Add("Cookie", "a=1; sbx_access=secret")
	h.Add("Cookie", "b=2")
	stripCookie(h, accessCookie)
	if got := h.Get("Cookie"); got != "a=1; b=2" {
		t.Errorf("Cookie = %q", got)
	}
}

func TestRewriteTargets(t *testing.T) {
	v := []any{map[string]any{
		"webSocketDebuggerUrl": "ws://localhost/devtools/page/ABC",
		"devtoolsFrontendUrl":  "/devtools/inspector.html?ws=localhost/devtools/page/ABC",
	}}
	rewriteTargets(v, "ws://h:7070/vms/vm-00000001/cdp", "1.x", true)
	m := v[0].(map[string]any)
	if got := m["webSocketDebuggerUrl"]; got != "ws://h:7070/vms/vm-00000001/cdp/devtools/page/ABC?access_token=1.x" {
		t.Errorf("webSocketDebuggerUrl = %v", got)
	}
	if _, ok := m["devtoolsFrontendUrl"]; ok {
		t.Error("devtoolsFrontendUrl should be removed")
	}
}

func TestHealthzWithoutAuth(t *testing.T) {
	s, _ := newAccountServer(t)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok"`) {
		t.Errorf("healthz: %d %s", w.Code, w.Body.String())
	}
}
