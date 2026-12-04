package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newAuth(t *testing.T) (*Auth, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "api-token")
	a, err := LoadAuth(p)
	if err != nil {
		t.Fatal(err)
	}
	return a, p
}

func TestLoadAuthGeneratesPrivateTokenOnce(t *testing.T) {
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
	if string(a.apiToken) != string(b.apiToken) {
		t.Error("token changed on reload")
	}
	short := filepath.Join(t.TempDir(), "short")
	os.WriteFile(short, []byte("abc\n"), 0o600)
	if _, err := LoadAuth(short); err == nil {
		t.Error("expected error for short token")
	}
}

func TestAccessTokenScopedToVMAndExpiry(t *testing.T) {
	a, _ := newAuth(t)
	now := time.Unix(1_800_000_000, 0)
	tok, exp := a.IssueAccess("vm-00000001", time.Hour, now)
	if !exp.Equal(now.Add(time.Hour)) {
		t.Errorf("exp = %v", exp)
	}
	if !a.verifyAccess("vm-00000001", tok, now) {
		t.Error("valid token rejected")
	}
	if a.verifyAccess("vm-00000002", tok, now) {
		t.Error("token accepted for another vm")
	}
	if a.verifyAccess("vm-00000001", tok, exp) {
		t.Error("expired token accepted")
	}
	exp2, sig, _ := strings.Cut(tok, ".")
	if a.verifyAccess("vm-00000001", exp2+"0."+sig, now) {
		t.Error("token with modified expiry accepted")
	}
	other, _ := newAuth(t)
	if other.verifyAccess("vm-00000001", tok, now) {
		t.Error("token accepted with another api token")
	}
}

func TestRequireAPI(t *testing.T) {
	a, _ := newAuth(t)
	h := a.requireAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	access, _ := a.IssueAccess("vm-00000001", time.Hour, time.Now())
	cases := []struct {
		header string
		want   int
	}{
		{"", http.StatusUnauthorized},
		{"Bearer wrong", http.StatusUnauthorized},
		{"Bearer " + access, http.StatusUnauthorized},
		{"Bearer " + string(a.apiToken), http.StatusOK},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/v1/vms", nil)
		if c.header != "" {
			r.Header.Set("Authorization", c.header)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("Authorization %q: status %d, want %d", c.header, w.Code, c.want)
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
