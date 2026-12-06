package account

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/chan-mai/sandbox/orchestrator/internal/sandbox"
)

func TestParse(t *testing.T) {
	for _, ok := range []string{"alice", "a", "bob.smith_2-x", "0a"} {
		if err := ValidateUserName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Alice", "a b", ".a", "-a", "a:b", "abcdefghijabcdefghijabcdefghijabc"} {
		if err := ValidateUserName(bad); !errors.Is(err, sandbox.ErrInvalid) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if r, err := ParseRole("admin"); err != nil || r != RoleAdmin {
		t.Errorf("ParseRole(admin) = %q %v", r, err)
	}
	if _, err := ParseRole("root"); !errors.Is(err, sandbox.ErrInvalid) {
		t.Errorf("ParseRole(root): %v", err)
	}
}

func openStore(t *testing.T) (*Store, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "accounts.json")
	s, err := Open(p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s, p
}

var credSeq byte

// 招待リンク経由でユーザ作成
func addUser(t *testing.T, s *Store, name string, role Role) *User {
	t.Helper()
	token, _, err := s.CreateInvitation(role)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.NewUser(name)
	if err != nil {
		t.Fatal(err)
	}
	credSeq++
	if _, err := s.AddPasskey(u, "pk", webauthn.Credential{ID: []byte{credSeq}}, token); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestAuthenticate(t *testing.T) {
	s, p := openStore(t)
	now := time.Unix(1_800_000_000, 0)
	s.now = func() time.Time { return now }
	addUser(t, s, "alice", RoleAdmin)
	addUser(t, s, "bob", RoleUser)

	session, _, err := s.CreateSession("bob")
	if err != nil {
		t.Fatal(err)
	}
	key, keyToken, err := s.CreateAPIKey("alice", "ci", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if pr, ok := s.Authenticate(session); !ok || pr.User != "bob" || pr.Role != RoleUser || pr.Kind != KindSession {
		t.Errorf("session: %+v %v", pr, ok)
	}
	if pr, ok := s.Authenticate(keyToken); !ok || pr.User != "alice" || pr.Role != RoleAdmin || pr.Kind != KindAPIKey || pr.TokenID != key.ID {
		t.Errorf("api key: %+v %v", pr, ok)
	}
	for _, bad := range []string{"", "x", keyToken + "x", keyToken[:len(keyToken)-1], "sbs" + keyToken[3:]} {
		if _, ok := s.Authenticate(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}

	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("store file mode: %v %v", fi, err)
	}
	reopened, err := Open(p, s.log)
	if err != nil {
		t.Fatal(err)
	}
	reopened.now = s.now
	if _, ok := reopened.Authenticate(keyToken); !ok {
		t.Error("api key lost on reopen")
	}

	now = now.Add(24 * time.Hour)
	if _, ok := s.Authenticate(keyToken); ok {
		t.Error("expired api key accepted")
	}
	// 利用時点から7日へ延長
	if _, ok := s.Authenticate(session); !ok {
		t.Error("session rejected after 1 day")
	}
	now = now.Add(6 * 24 * time.Hour)
	if _, ok := s.Authenticate(session); !ok {
		t.Error("session expired before 7 days")
	}
	now = now.Add(6 * 24 * time.Hour)
	if _, ok := s.Authenticate(session); !ok {
		t.Error("session was not extended")
	}
	now = now.Add(SessionTTL)
	if _, ok := s.Authenticate(session); ok {
		t.Error("idle session accepted")
	}

	session, _, _ = s.CreateSession("bob")
	disabled := true
	if _, err := s.UpdateUser("bob", UserUpdate{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Authenticate(session); ok {
		t.Error("session of disabled user accepted")
	}
	if _, _, err := s.CreateSession("bob"); !errors.Is(err, sandbox.ErrNotFound) {
		t.Errorf("CreateSession for disabled user: %v", err)
	}
	disabled = false
	s.UpdateUser("bob", UserUpdate{Disabled: &disabled})
	if _, ok := s.Authenticate(session); !ok {
		t.Error("session rejected after re-enabling")
	}
	if err := s.DeleteUser("bob"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Authenticate(session); ok {
		t.Error("session of deleted user accepted")
	}
}

func TestAPIKeyOwnership(t *testing.T) {
	s, _ := openStore(t)
	k, _, _ := s.CreateAPIKey("bob", "laptop", 0)
	s.CreateAPIKey("alice", "ci", 0)
	if got := s.ListAPIKeys("bob"); len(got) != 1 || got[0].ID != k.ID || got[0].ExpiresAt != nil {
		t.Errorf("ListAPIKeys(bob) = %+v", got)
	}
	if got := s.ListAPIKeys(""); len(got) != 2 {
		t.Errorf("ListAPIKeys() = %+v", got)
	}
	if err := s.DeleteAPIKey("alice", k.ID); !errors.Is(err, sandbox.ErrNotFound) {
		t.Errorf("delete other's key: %v", err)
	}
	if err := s.DeleteAPIKey("", k.ID); err != nil {
		t.Errorf("admin delete: %v", err)
	}
	for _, name := range []string{"", " x", "a\nb"} {
		if _, _, err := s.CreateAPIKey("bob", name, 0); !errors.Is(err, sandbox.ErrInvalid) {
			t.Errorf("name %q: %v", name, err)
		}
	}
	if _, _, err := s.CreateAPIKey("bob", "x", 400*24*time.Hour); !errors.Is(err, sandbox.ErrInvalid) {
		t.Errorf("long ttl: %v", err)
	}
}

func TestInvitation(t *testing.T) {
	s, _ := openStore(t)
	now := time.Unix(1_800_000_000, 0)
	s.now = func() time.Time { return now }
	if _, _, err := s.CreateInvitation("root"); !errors.Is(err, sandbox.ErrInvalid) {
		t.Errorf("invitation with unknown role: %v", err)
	}
	token, inv, err := s.CreateInvitation(RoleAdmin)
	if err != nil || inv.User != "" || inv.Role != RoleAdmin {
		t.Fatalf("CreateInvitation = %+v %v", inv, err)
	}
	if e, ok := s.Enrollment(token); !ok || e.User != "" || e.Role != RoleAdmin {
		t.Errorf("Enrollment = %+v %v", e, ok)
	}
	if _, err := s.NewUser("Bad Name"); !errors.Is(err, sandbox.ErrInvalid) {
		t.Errorf("NewUser invalid: %v", err)
	}
	u, err := s.NewUser("alice")
	if err != nil || len(u.WebAuthnID()) != 32 {
		t.Fatalf("NewUser: %v %v", u, err)
	}
	// 登録完了までユーザ非作成
	if got := s.Users(); len(got) != 0 {
		t.Errorf("Users before registration = %+v", got)
	}
	if _, err := s.AddPasskey(u, "laptop", webauthn.Credential{ID: []byte{1}}, token); err != nil {
		t.Fatal(err)
	}
	if got := s.Users(); len(got) != 1 || got[0].Name != "alice" || got[0].Role != RoleAdmin || got[0].Passkeys != 1 || got[0].CreatedAt.IsZero() {
		t.Errorf("Users = %+v", got)
	}
	if _, err := s.AddPasskey(NewUserWithHandle("carol", u.WebAuthnID()), "x", webauthn.Credential{ID: []byte{2}}, token); !errors.Is(err, sandbox.ErrInvalid) {
		t.Errorf("invitation reused: %v", err)
	}
	if _, err := s.NewUser("alice"); !errors.Is(err, sandbox.ErrConflict) {
		t.Errorf("NewUser existing: %v", err)
	}
	// 同名の同時登録は後着が失敗
	t1, _, _ := s.CreateInvitation(RoleUser)
	t2, _, _ := s.CreateInvitation(RoleUser)
	b1, _ := s.NewUser("bob")
	b2, _ := s.NewUser("bob")
	if _, err := s.AddPasskey(b1, "pk", webauthn.Credential{ID: []byte{3}}, t1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPasskey(b2, "pk", webauthn.Credential{ID: []byte{4}}, t2); !errors.Is(err, sandbox.ErrConflict) {
		t.Errorf("duplicate name: %v", err)
	}
	if _, ok := s.Enrollment(t2); !ok {
		t.Error("invitation consumed by failed registration")
	}
	now = now.Add(EnrollmentTTL)
	if _, ok := s.Enrollment(t2); ok {
		t.Error("expired invitation accepted")
	}
}

func TestEnrollmentAndPasskeys(t *testing.T) {
	s, _ := openStore(t)
	now := time.Unix(1_800_000_000, 0)
	s.now = func() time.Time { return now }
	addUser(t, s, "alice", RoleAdmin)
	bob := addUser(t, s, "bob", RoleUser)
	if _, _, err := s.CreateEnrollment("mallory"); !errors.Is(err, sandbox.ErrNotFound) {
		t.Errorf("enrollment for unknown user: %v", err)
	}
	token, _, err := s.CreateEnrollment("bob")
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := s.Enrollment(token); !ok || e.User != "bob" || e.Role != RoleUser {
		t.Errorf("Enrollment = %+v %v", e, ok)
	}
	u, err := s.WebAuthnUser("bob")
	if err != nil || string(u.WebAuthnID()) != string(bob.WebAuthnID()) {
		t.Fatalf("WebAuthnUser: %v %v", u, err)
	}
	alice, _ := s.WebAuthnUser("alice")
	cred := webauthn.Credential{ID: []byte{11}}
	if _, err := s.AddPasskey(alice, "x", cred, token); !errors.Is(err, sandbox.ErrInvalid) {
		t.Errorf("enrollment used for another user: %v", err)
	}
	pk, err := s.AddPasskey(u, "laptop", cred, token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPasskey(u, "again", webauthn.Credential{ID: []byte{12}}, token); !errors.Is(err, sandbox.ErrInvalid) {
		t.Errorf("enrollment reused: %v", err)
	}
	if got, err := s.UserByHandle(u.WebAuthnID()); err != nil || got.Name != "bob" || len(got.WebAuthnCredentials()) != 2 {
		t.Errorf("UserByHandle = %+v %v", got, err)
	}
	cred.Authenticator.SignCount = 5
	if err := s.UsePasskey("bob", cred); err != nil {
		t.Error(err)
	}
	if got := s.ListPasskeys("bob"); len(got) != 2 || got[1].LastUsedAt == nil {
		t.Errorf("ListPasskeys = %+v", got)
	}
	if err := s.DeletePasskey("bob", pk.ID, false); err != nil {
		t.Error(err)
	}
	last := s.ListPasskeys("bob")[0]
	if err := s.DeletePasskey("bob", last.ID, true); !errors.Is(err, sandbox.ErrConflict) {
		t.Errorf("delete last passkey: %v", err)
	}

	expired, _, _ := s.CreateEnrollment("bob")
	now = now.Add(EnrollmentTTL)
	if _, ok := s.Enrollment(expired); ok {
		t.Error("expired enrollment accepted")
	}
	disabled := true
	s.UpdateUser("bob", UserUpdate{Disabled: &disabled})
	if _, err := s.UserByHandle(u.WebAuthnID()); err == nil {
		t.Error("disabled user found by handle")
	}
	pending, _, _ := s.CreateEnrollment("bob")
	if _, ok := s.Enrollment(pending); ok {
		t.Error("enrollment of disabled user accepted")
	}
}

func TestUserManagement(t *testing.T) {
	s, _ := openStore(t)
	addUser(t, s, "alice", RoleAdmin)
	addUser(t, s, "bob", RoleUser)
	s.CreateAPIKey("bob", "ci", 0)
	s.CreateSession("bob")
	s.CreateEnrollment("bob")

	user, disabled := RoleUser, true
	if _, err := s.UpdateUser("alice", UserUpdate{Role: &user}); !errors.Is(err, sandbox.ErrConflict) {
		t.Errorf("demote last admin: %v", err)
	}
	if _, err := s.UpdateUser("alice", UserUpdate{Disabled: &disabled}); !errors.Is(err, sandbox.ErrConflict) {
		t.Errorf("disable last admin: %v", err)
	}
	if err := s.DeleteUser("alice"); !errors.Is(err, sandbox.ErrConflict) {
		t.Errorf("delete last admin: %v", err)
	}
	root := Role("root")
	if _, err := s.UpdateUser("bob", UserUpdate{Role: &root}); !errors.Is(err, sandbox.ErrInvalid) {
		t.Errorf("unknown role: %v", err)
	}
	admin := RoleAdmin
	if u, err := s.UpdateUser("bob", UserUpdate{Role: &admin}); err != nil || u.Role != RoleAdmin {
		t.Fatalf("promote bob = %+v %v", u, err)
	}
	if u, err := s.UpdateUser("alice", UserUpdate{Role: &user, Disabled: &disabled}); err != nil || u.Role != RoleUser || !u.Disabled {
		t.Errorf("demote alice = %+v %v", u, err)
	}
	if _, err := s.UpdateUser("mallory", UserUpdate{Role: &user}); !errors.Is(err, sandbox.ErrNotFound) {
		t.Errorf("update unknown: %v", err)
	}
	if err := s.DeleteUser("alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.User("alice"); !errors.Is(err, sandbox.ErrNotFound) {
		t.Errorf("deleted user: %v", err)
	}
	if err := s.DeleteUser("bob"); !errors.Is(err, sandbox.ErrConflict) {
		t.Errorf("delete remaining admin: %v", err)
	}

	addUser(t, s, "carol", RoleUser)
	_, key, _ := s.CreateAPIKey("carol", "ci", 0)
	session, _, _ := s.CreateSession("carol")
	enroll, _, _ := s.CreateEnrollment("carol")
	if err := s.DeleteUser("carol"); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{key, session} {
		if _, ok := s.Authenticate(token); ok {
			t.Errorf("token of deleted user accepted: %s", token[:3])
		}
	}
	if len(s.ListAPIKeys("carol")) != 0 || len(s.data.Sessions) != 1 {
		t.Errorf("leftover api keys %d, sessions %d", len(s.ListAPIKeys("carol")), len(s.data.Sessions))
	}
	if _, ok := s.Enrollment(enroll); ok {
		t.Error("enrollment of deleted user accepted")
	}
	// 削除後の同名再登録
	addUser(t, s, "carol", RoleUser)
}

func TestCreateFirstUser(t *testing.T) {
	s, _ := openStore(t)
	if s.HasUsers() {
		t.Fatal("empty store has users")
	}
	a, _ := s.NewUser("alice")
	b, _ := s.NewUser("bob")
	if _, err := s.CreateFirstUser(a, "pk", webauthn.Credential{ID: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	if u, err := s.User("alice"); err != nil || u.Role != RoleAdmin || u.Passkeys != 1 {
		t.Errorf("first user = %+v %v", u, err)
	}
	if _, err := s.CreateFirstUser(b, "pk", webauthn.Credential{ID: []byte{2}}); !errors.Is(err, sandbox.ErrConflict) {
		t.Errorf("second first user: %v", err)
	}
	if !s.HasUsers() {
		t.Error("HasUsers false after registration")
	}
}

func TestRenameUser(t *testing.T) {
	s, _ := openStore(t)
	addUser(t, s, "alice", RoleAdmin)
	u := addUser(t, s, "bob", RoleUser)
	_, key, _ := s.CreateAPIKey("bob", "ci", 0)
	session, _, _ := s.CreateSession("bob")
	enroll, _, _ := s.CreateEnrollment("bob")
	if err := s.RenameUser("bob", "alice"); !errors.Is(err, sandbox.ErrConflict) {
		t.Errorf("rename to existing: %v", err)
	}
	if err := s.RenameUser("bob", "Bad"); !errors.Is(err, sandbox.ErrInvalid) {
		t.Errorf("rename to invalid: %v", err)
	}
	if err := s.RenameUser("mallory", "x"); !errors.Is(err, sandbox.ErrNotFound) {
		t.Errorf("rename unknown: %v", err)
	}
	if err := s.RenameUser("bob", "robert"); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{key, session} {
		if p, ok := s.Authenticate(token); !ok || p.User != "robert" || p.Role != RoleUser {
			t.Errorf("after rename %s: %+v %v", token[:3], p, ok)
		}
	}
	if e, ok := s.Enrollment(enroll); !ok || e.User != "robert" {
		t.Errorf("enrollment after rename: %+v %v", e, ok)
	}
	if got, err := s.UserByHandle(u.WebAuthnID()); err != nil || got.Name != "robert" {
		t.Errorf("UserByHandle after rename: %+v %v", got, err)
	}
	if _, err := s.User("bob"); !errors.Is(err, sandbox.ErrNotFound) {
		t.Errorf("old name: %v", err)
	}
}
