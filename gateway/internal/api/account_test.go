package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/chan-mai/sandbox/gateway/internal/account"
	"github.com/chan-mai/sandbox/gateway/internal/cluster"
)

func newAccountServer(t *testing.T) (*Server, *account.Store) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := account.Open(filepath.Join(t.TempDir(), "accounts.json"), log)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := newAuth(t)
	s, err := New(newFakeBackend(), a, st, log, Options{WebAuthnOrigin: "https://sandbox.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	for i, u := range []struct {
		name string
		role account.Role
	}{{"alice", account.RoleAdmin}, {"bob", account.RoleUser}} {
		token, _, _ := st.CreateInvitation(u.role)
		nu, err := st.NewUser(u.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddPasskey(nu, "pk", webauthn.Credential{ID: []byte{byte(i)}}, token); err != nil {
			t.Fatal(err)
		}
	}
	return s, st
}

func TestAccountMiddleware(t *testing.T) {
	s, st := newAccountServer(t)
	aliceSession, _, _ := st.CreateSession("alice")
	_, aliceKey, _ := st.CreateAPIKey("alice", "ci", 0)
	bobSession, _, _ := st.CreateSession("bob")
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	cases := []struct {
		name  string
		h     http.Handler
		token string
		want  int
	}{
		{"no token", s.authenticate(ok), "", http.StatusUnauthorized},
		{"access token", s.authenticate(ok), "1.1.x", http.StatusUnauthorized},
		{"user session", s.authenticate(ok), bobSession, http.StatusOK},
		{"user for admin", s.authenticate(requireAdmin(ok)), bobSession, http.StatusForbidden},
		{"admin key for admin", s.authenticate(requireAdmin(ok)), aliceKey, http.StatusOK},
		{"api key for session", s.authenticate(requireSession(ok)), aliceKey, http.StatusForbidden},
		{"session for session", s.authenticate(requireSession(ok)), aliceSession, http.StatusOK},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/v1/x", nil)
		if c.token != "" {
			r.Header.Set("Authorization", "Bearer "+c.token)
		}
		w := httptest.NewRecorder()
		c.h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: status %d, want %d", c.name, w.Code, c.want)
		}
	}
}

func TestFilter(t *testing.T) {
	s, st := newAccountServer(t)
	session, _, _ := st.CreateSession("alice")
	var got map[string]bool
	h := s.authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		admin := r.URL.Query().Get("admin") == "1"
		match := filterOf(r, admin)
		got = map[string]bool{"alice@n1": match("alice", "n1"), "bob@n1": match("bob", "n1"), "bob@n2": match("bob", "n2"), "@n1": match("", "n1")}
	}))
	cases := []struct {
		query string
		want  map[string]bool
	}{
		{"", map[string]bool{"alice@n1": true, "bob@n1": false, "bob@n2": false, "@n1": false}},
		{"admin=0&owner=bob&node=n2", map[string]bool{"alice@n1": true, "bob@n1": false, "bob@n2": false, "@n1": false}},
		{"admin=1", map[string]bool{"alice@n1": true, "bob@n1": true, "bob@n2": true, "@n1": true}},
		{"admin=1&owner=bob", map[string]bool{"alice@n1": false, "bob@n1": true, "bob@n2": true, "@n1": false}},
		{"admin=1&owner=", map[string]bool{"alice@n1": false, "bob@n1": false, "bob@n2": false, "@n1": true}},
		{"admin=1&node=n2", map[string]bool{"alice@n1": false, "bob@n1": false, "bob@n2": true, "@n1": false}},
		{"admin=1&owner=bob&node=n1", map[string]bool{"alice@n1": false, "bob@n1": true, "bob@n2": false, "@n1": false}},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/v1/vms?"+c.query, nil)
		r.Header.Set("Authorization", "Bearer "+session)
		h.ServeHTTP(httptest.NewRecorder(), r)
		for k, v := range c.want {
			if got[k] != v {
				t.Errorf("%q: match(%q) = %v, want %v", c.query, k, got[k], v)
			}
		}
	}
}

func TestEnrollmentURLUsesFragment(t *testing.T) {
	s, st := newAccountServer(t)
	res, err := s.issueEnrollment("bob")
	if err != nil {
		t.Fatal(err)
	}
	u, err := http.NewRequest(http.MethodGet, res.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.URL.Host != "sandbox.example.com" || u.URL.Path != "/enroll" || u.URL.RawQuery != "" || u.URL.Fragment == "" {
		t.Errorf("enrollment url = %s", res.URL)
	}
	token := u.URL.Fragment[len("token="):]
	if e, ok := st.Enrollment(token); !ok || e.User != "bob" {
		t.Errorf("Enrollment = %+v %v", e, ok)
	}
	if _, err := s.issueEnrollment("mallory"); err == nil {
		t.Error("enrollment issued for unknown user")
	}
	inv, err := s.issueInvitation(account.RoleAdmin)
	if err != nil || inv.User != "" || inv.Role != account.RoleAdmin || !strings.HasPrefix(inv.URL, "https://sandbox.example.com/enroll#token=") {
		t.Errorf("invitation = %+v %v", inv, err)
	}
}

func TestUserAdminEndpoints(t *testing.T) {
	s, st := newAccountServer(t)
	h := s.Handler()
	aliceSession, _, _ := st.CreateSession("alice")
	_, aliceKey, _ := st.CreateAPIKey("alice", "ci", 0)
	do := func(method, path, token, body string) int {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	cases := []struct {
		method, path, token, body string
		want                      int
	}{
		{"POST", "/v1/admin/invitations", aliceKey, `{"role":"user"}`, http.StatusForbidden},
		{"POST", "/v1/admin/invitations", aliceSession, `{"role":"root"}`, http.StatusBadRequest},
		{"POST", "/v1/admin/invitations", aliceSession, `{"role":"user"}`, http.StatusCreated},
		{"GET", "/v1/admin/users/bob", aliceKey, ``, http.StatusOK},
		{"GET", "/v1/admin/users/mallory", aliceKey, ``, http.StatusNotFound},
		{"PATCH", "/v1/admin/users/bob", aliceKey, `{"disabled":true}`, http.StatusForbidden},
		{"PATCH", "/v1/admin/users/alice", aliceSession, `{"role":"user"}`, http.StatusConflict},
		{"DELETE", "/v1/admin/users/alice", aliceSession, ``, http.StatusConflict},
		{"PATCH", "/v1/admin/users/bob", aliceSession, `{"role":"admin","disabled":true}`, http.StatusOK},
		{"DELETE", "/v1/admin/users/bob", aliceSession, ``, http.StatusNoContent},
		{"DELETE", "/v1/admin/users/bob", aliceSession, ``, http.StatusNotFound},
	}
	for _, c := range cases {
		if got := do(c.method, c.path, c.token, c.body); got != c.want {
			t.Errorf("%s %s %s: status %d, want %d", c.method, c.path, c.body, got, c.want)
		}
	}
}

func TestEnrollEndpoints(t *testing.T) {
	s, st := newAccountServer(t)
	h := s.Handler()
	post := func(path, body string) (int, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
		return w.Code, w.Body.String()
	}
	inv, _, _ := st.CreateInvitation(account.RoleUser)
	code, body := post("/v1/auth/passkey/enrollment", `{"token":"`+inv+`"}`)
	var e map[string]any
	json.Unmarshal([]byte(body), &e)
	if _, hasUser := e["user"]; code != http.StatusOK || e["role"] != "user" || hasUser {
		t.Errorf("invitation info: %d %s", code, body)
	}
	if code, _ := post("/v1/auth/passkey/enrollment", `{"token":"sbe_0000000000000000_x"}`); code != http.StatusBadRequest {
		t.Errorf("invalid token: %d", code)
	}
	if code, _ := post("/v1/auth/passkey/enroll/options", `{"token":"`+inv+`","user":"bob"}`); code != http.StatusConflict {
		t.Errorf("existing name: %d", code)
	}
	if code, _ := post("/v1/auth/passkey/enroll/options", `{"token":"`+inv+`","user":"Bad"}`); code != http.StatusBadRequest {
		t.Errorf("invalid name: %d", code)
	}
	code, body = post("/v1/auth/passkey/enroll/options", `{"token":"`+inv+`","user":"carol"}`)
	var opts struct {
		Options struct {
			User struct {
				Name string `json:"name"`
			} `json:"user"`
		} `json:"options"`
	}
	json.Unmarshal([]byte(body), &opts)
	if code != http.StatusOK || opts.Options.User.Name != "carol" {
		t.Errorf("new user options: %d %s", code, body)
	}
	if _, err := st.User("carol"); err == nil {
		t.Error("user created before passkey registration")
	}
}

func TestNewRejectsInvalidOrigin(t *testing.T) {
	a, _ := newAuth(t)
	for _, origin := range []string{"sandbox.example.com", "ftp://x", "https://x/path"} {
		if _, err := New(nil, a, nil, nil, Options{WebAuthnOrigin: origin}); err == nil {
			t.Errorf("origin %q accepted", origin)
		}
	}
}

func TestSetupEndpoints(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, _ := account.Open(filepath.Join(t.TempDir(), "accounts.json"), log)
	a, _ := newAuth(t)
	s, _ := New(nil, a, st, log, Options{WebAuthnOrigin: "https://sandbox.example.com"})
	h := s.Handler()
	call := func(method, path, body string) (int, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w.Code, w.Body.String()
	}
	if code, body := call("GET", "/v1/auth/setup", ""); code != http.StatusOK || !strings.Contains(body, "true") {
		t.Errorf("setup before registration: %d %s", code, body)
	}
	if code, _ := call("POST", "/v1/auth/passkey/enroll/options", `{"user":"alice"}`); code != http.StatusOK {
		t.Errorf("setup options: %d", code)
	}
	u, _ := st.NewUser("alice")
	st.CreateFirstUser(u, "pk", webauthn.Credential{ID: []byte{1}})
	if code, body := call("GET", "/v1/auth/setup", ""); code != http.StatusOK || !strings.Contains(body, "false") {
		t.Errorf("setup after registration: %d %s", code, body)
	}
	if code, _ := call("POST", "/v1/auth/passkey/enroll/options", `{"user":"bob"}`); code != http.StatusBadRequest {
		t.Errorf("setup options after registration: %d", code)
	}
}

func TestDeleteUserDeletesResources(t *testing.T) {
	s, st := newAccountServer(t)
	fb := s.b.(*fakeBackend)
	fb.vms["vm-0000000a"] = cluster.VM{ID: "vm-0000000a", Owner: "bob", Node: "n1"}
	fb.vms["vm-0000000b"] = cluster.VM{ID: "vm-0000000b", Owner: "alice", Node: "n1"}
	fb.vms["vm-0000000c"] = cluster.VM{ID: "vm-0000000c", Owner: "ghost", Node: "n1"}
	h := s.Handler()
	session, _, _ := st.CreateSession("alice")
	del := func(name string) int {
		r := httptest.NewRequest("DELETE", "/v1/admin/users/"+name, nil)
		r.Header.Set("Authorization", "Bearer "+session)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if code := del("bob"); code != http.StatusNoContent {
		t.Fatalf("delete bob: %d", code)
	}
	if _, ok := fb.vms["vm-0000000a"]; ok {
		t.Error("vm of deleted user kept")
	}
	if _, ok := fb.vms["vm-0000000b"]; !ok {
		t.Error("vm of other user deleted")
	}
	if code := del("bob"); code != http.StatusNotFound {
		t.Errorf("delete bob again: %d", code)
	}
	// アカウント削除済み, VM残存時の再実行
	if code := del("ghost"); code != http.StatusNoContent {
		t.Errorf("delete leftovers of ghost: %d", code)
	}
	if _, ok := fb.vms["vm-0000000c"]; ok {
		t.Error("leftover vm kept")
	}
	if want := []string{"bob", "ghost"}; !slices.Equal(fb.deletedOwners, want) {
		t.Errorf("deleted owners = %v, want %v", fb.deletedOwners, want)
	}
}

func TestNameOwnedByDeletedUser(t *testing.T) {
	s, st := newAccountServer(t)
	fb := s.b.(*fakeBackend)
	fb.vms["vm-0000000a"] = cluster.VM{ID: "vm-0000000a", Owner: "ghost", Node: "n1"}
	h := s.Handler()
	inv, _, _ := st.CreateInvitation(account.RoleUser)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/v1/auth/passkey/enroll/options", strings.NewReader(`{"token":"`+inv+`","user":"ghost"}`)))
	if w.Code != http.StatusConflict {
		t.Errorf("register name owned by deleted user: %d", w.Code)
	}
	session, _, _ := st.CreateSession("bob")
	r := httptest.NewRequest("PATCH", "/v1/me", strings.NewReader(`{"name":"ghost"}`))
	r.Header.Set("Authorization", "Bearer "+session)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusConflict {
		t.Errorf("rename to name owned by deleted user: %d", w.Code)
	}
	if _, err := st.User("bob"); err != nil {
		t.Errorf("bob renamed: %v", err)
	}
	// 既存ユーザ名は所有VMの有無より先に判定
	fb.vms["vm-0000000b"] = cluster.VM{ID: "vm-0000000b", Owner: "alice", Node: "n1"}
	r = httptest.NewRequest("PATCH", "/v1/me", strings.NewReader(`{"name":"alice"}`))
	r.Header.Set("Authorization", "Bearer "+session)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "already exists") {
		t.Errorf("rename to existing user: %d %s", w.Code, w.Body.String())
	}
}
