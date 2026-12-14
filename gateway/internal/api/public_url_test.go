package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chan-mai/sandbox/gateway/internal/cluster"
)

func TestNewRejectsInvalidPublicURL(t *testing.T) {
	a, _ := newAuth(t)
	for _, v := range []string{"sandbox.example.com", "ftp://x", "https://x/path", "https://x/?q=1", "https://u@x", "https://",
		"https://x:bad", "https://x:0", "https://x:65536", "https://x:", "https://:443", "https://[::1", "https://[zz]", "https://::1",
		"https://sandbox.example.com]", "https://sandbox.example.com]:8443", "https://sand]box.example.com"} {
		if _, err := New(nil, a, nil, nil, Options{WebAuthnOrigin: "https://sandbox.example.com", PublicURL: v}); err == nil {
			t.Errorf("public url %q accepted", v)
		}
	}
	for _, v := range []string{"", "https://sandbox.example.com", "http://sandbox.example.com:8080/", "https://x:65535", "https://[::1]:8443"} {
		if _, err := New(nil, a, nil, nil, Options{WebAuthnOrigin: "https://sandbox.example.com", PublicURL: v}); err != nil {
			t.Errorf("public url %q rejected: %v", v, err)
		}
	}
	_, err := New(nil, a, nil, nil, Options{WebAuthnOrigin: "https://sandbox.example.com", PublicURL: "https://admin:secret@sandbox.example.com"})
	if err == nil || strings.Contains(err.Error(), "admin") || strings.Contains(err.Error(), "secret") {
		t.Errorf("user info url: %v", err)
	}
}

// url.Parseの検証に依存しない確認
func TestValidPublicHost(t *testing.T) {
	for _, h := range []string{"", "x:", ":443", "x:0", "x:65536", "x:+80", "::1", "a:b:443", "[zz]", "[::1", "[::1]x", "[::1]:", "[1.2.3.4]", "[fe80::1%eth0]", "x]", "x]:443", "x[y"} {
		if validPublicHost(h) {
			t.Errorf("host %q accepted", h)
		}
	}
	for _, h := range []string{"x", "x:443", "1.2.3.4:80", "[::1]", "[::1]:8443", "[::ffff:1.2.3.4]:80"} {
		if !validPublicHost(h) {
			t.Errorf("host %q rejected", h)
		}
	}
}

func accessURLs(t *testing.T, publicURL, path, host, proto string) map[string]string {
	t.Helper()
	s, st := newAccountServer(t)
	public, err := parsePublicURL(publicURL)
	if err != nil {
		t.Fatal(err)
	}
	s.publicURL = public
	s.previewDomain = "preview.example.com"
	s.b.(*fakeBackend).vms["vm-0000000b"] = cluster.VM{ID: "vm-0000000b", Owner: "alice", Node: "n1"}
	session, _, _ := st.CreateSession("alice")
	r := httptest.NewRequest("POST", path, nil)
	r.Host = host
	if proto != "" {
		r.Header.Set("X-Forwarded-Proto", proto)
	}
	r.Header.Set("Authorization", "Bearer "+session)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
	var res map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	token, _ := res["token"].(string)
	out := map[string]string{}
	for _, k := range []string{"desktop_url", "cdp_url", "agent_url", "url"} {
		if v, ok := res[k].(string); ok {
			out[k] = strings.ReplaceAll(v, token, "TOKEN")
		}
	}
	return out
}

func TestAccessURLs(t *testing.T) {
	cases := []struct {
		name, publicURL, host, proto string
		want                         map[string]string
	}{
		{"request origin", "", "10.0.0.1:7070", "https", map[string]string{
			"desktop_url": "https://10.0.0.1:7070/vms/vm-0000000b/desktop/?access_token=TOKEN",
			"cdp_url":     "https://10.0.0.1:7070/vms/vm-0000000b/cdp",
			"agent_url":   "https://10.0.0.1:7070/vms/vm-0000000b/agent",
		}},
		// cdp, agentはAPI呼出し元向け
		{"public url", "https://sandbox.example.com", "127.0.0.1:7070", "", map[string]string{
			"desktop_url": "https://sandbox.example.com/vms/vm-0000000b/desktop/?access_token=TOKEN",
			"cdp_url":     "http://127.0.0.1:7070/vms/vm-0000000b/cdp",
			"agent_url":   "http://127.0.0.1:7070/vms/vm-0000000b/agent",
		}},
	}
	for _, c := range cases {
		got := accessURLs(t, c.publicURL, "/v1/vms/vm-0000000b/access", c.host, c.proto)
		for k, want := range c.want {
			if got[k] != want {
				t.Errorf("%s: %s = %q, want %q", c.name, k, got[k], want)
			}
		}
	}
}

func TestPortAccessURL(t *testing.T) {
	cases := []struct {
		name, publicURL, host, proto, want string
	}{
		{"request origin", "", "127.0.0.1:7070", "", "http://p3000-vm-0000000b.preview.example.com:7070/?access_token=TOKEN"},
		{"public url without port", "https://sandbox.example.com", "127.0.0.1:7070", "", "https://p3000-vm-0000000b.preview.example.com/?access_token=TOKEN"},
		{"public url with port", "https://sandbox.example.com:8443", "127.0.0.1:7070", "http", "https://p3000-vm-0000000b.preview.example.com:8443/?access_token=TOKEN"},
	}
	for _, c := range cases {
		got := accessURLs(t, c.publicURL, "/v1/vms/vm-0000000b/ports/3000/access", c.host, c.proto)
		if got["url"] != c.want {
			t.Errorf("%s: url = %q, want %q", c.name, got["url"], c.want)
		}
	}
}
