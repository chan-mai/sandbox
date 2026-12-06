package account

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/chan-mai/sandbox/gateway/internal/apierr"
)

type Role string

const (
	RoleAdmin Role = "admin"
	RoleUser  Role = "user"
)

const (
	SessionTTL    = 7 * 24 * time.Hour
	EnrollmentTTL = time.Hour
	// 最終使用日時, セッション延長の書き込み間隔
	touchInterval = time.Minute
	maxAPIKeyTTL  = 365 * 24 * time.Hour
)

const (
	apiKeyPrefix     = "sbx"
	sessionPrefix    = "sbs"
	enrollmentPrefix = "sbe"
)

var userPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

func ValidateUserName(name string) error {
	if !userPattern.MatchString(name) {
		return fmt.Errorf("invalid user name %q, use 1-32 of a-z, 0-9, '.', '_', '-' starting with a letter or digit: %w", name, apierr.ErrInvalid)
	}
	return nil
}

func ParseRole(v string) (Role, error) {
	if r := Role(v); r == RoleAdmin || r == RoleUser {
		return r, nil
	}
	return "", fmt.Errorf("unknown role %q, use admin or user: %w", v, apierr.ErrInvalid)
}

type Kind string

const (
	KindSession Kind = "session"
	KindAPIKey  Kind = "api_key"
)

type Principal struct {
	User    string `json:"user"`
	Role    Role   `json:"role"`
	Kind    Kind   `json:"via"`
	TokenID string `json:"-"`
}

func (p Principal) Admin() bool { return p.Role == RoleAdmin }

type APIKey struct {
	ID         string     `json:"id"`
	User       string     `json:"user"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

type Passkey struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

type UserInfo struct {
	Name      string    `json:"name"`
	Role      Role      `json:"role"`
	Disabled  bool      `json:"disabled"`
	CreatedAt time.Time `json:"created_at"`
	Passkeys  int       `json:"passkeys"`
	APIKeys   int       `json:"api_keys"`
}

// User空は招待, 登録時に名前を指定
type Enrollment struct {
	User      string    `json:"user,omitempty"`
	Role      Role      `json:"role"`
	ExpiresAt time.Time `json:"expires_at"`
}

type storedAPIKey struct {
	APIKey
	Hash string `json:"hash"`
}

type storedPasskey struct {
	Passkey
	Credential webauthn.Credential `json:"credential"`
}

type session struct {
	ID        string    `json:"id"`
	User      string    `json:"user"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type enrollment struct {
	Enrollment
	ID   string `json:"id"`
	Hash string `json:"hash"`
}

type userData struct {
	Role      Role      `json:"role"`
	Disabled  bool      `json:"disabled,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// WebAuthnのuser handle
	Handle   []byte           `json:"handle"`
	Passkeys []*storedPasskey `json:"passkeys"`
}

type data struct {
	Users       map[string]*userData `json:"users"`
	APIKeys     []*storedAPIKey      `json:"api_keys"`
	Sessions    []*session           `json:"sessions"`
	Enrollments []*enrollment        `json:"enrollments"`
}

type Store struct {
	mu   sync.Mutex
	path string
	data data
	log  *slog.Logger
	now  func() time.Time
}

func Open(path string, log *slog.Logger) (*Store, error) {
	s := &Store{path: path, log: log, now: time.Now}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(raw, &s.data); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
	}
	if s.data.Users == nil {
		s.data.Users = map[string]*userData{}
	}
	return s, nil
}

// 呼び出し側でs.mu取得済み, 無効化済みは対象外
func (s *Store) activeUser(name string) *userData {
	if d := s.data.Users[name]; d != nil && !d.Disabled {
		return d
	}
	return nil
}

func (s *Store) Role(user string) (Role, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := s.activeUser(user); d != nil {
		return d.Role, true
	}
	return "", false
}

// 呼び出し側でs.mu取得済み, 期限切れ分は削除
func (s *Store) save() error {
	now := s.now()
	s.data.Sessions = slices.DeleteFunc(s.data.Sessions, func(x *session) bool { return !now.Before(x.ExpiresAt) })
	s.data.Enrollments = slices.DeleteFunc(s.data.Enrollments, func(x *enrollment) bool { return !now.Before(x.ExpiresAt) })
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func randomString(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// 形式: <prefix>_<ID>_<秘密値>
func newToken(prefix string) (id, token, hash string) {
	b := make([]byte, 8)
	rand.Read(b)
	id = hex.EncodeToString(b)
	token = prefix + "_" + id + "_" + randomString(32)
	return id, token, hashToken(token)
}

func parseToken(token string) (prefix, id string, ok bool) {
	parts := strings.SplitN(token, "_", 3)
	if len(parts) != 3 || len(parts[1]) != 16 || parts[2] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func hashMatches(token, hash string) bool {
	return subtle.ConstantTimeCompare([]byte(hashToken(token)), []byte(hash)) == 1
}

// 無効化, 削除済みユーザは認証失敗
func (s *Store) Authenticate(token string) (Principal, bool) {
	prefix, id, ok := parseToken(token)
	if !ok {
		return Principal{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var p Principal
	dirty := false
	switch prefix {
	case apiKeyPrefix:
		i := slices.IndexFunc(s.data.APIKeys, func(k *storedAPIKey) bool { return k.ID == id })
		if i < 0 {
			return Principal{}, false
		}
		k := s.data.APIKeys[i]
		if !hashMatches(token, k.Hash) || (k.ExpiresAt != nil && !now.Before(*k.ExpiresAt)) {
			return Principal{}, false
		}
		p = Principal{User: k.User, Kind: KindAPIKey, TokenID: k.ID}
		if k.LastUsedAt == nil || now.Sub(*k.LastUsedAt) >= touchInterval {
			t := now.UTC()
			k.LastUsedAt = &t
			dirty = true
		}
	case sessionPrefix:
		i := slices.IndexFunc(s.data.Sessions, func(x *session) bool { return x.ID == id })
		if i < 0 {
			return Principal{}, false
		}
		x := s.data.Sessions[i]
		if !hashMatches(token, x.Hash) || !now.Before(x.ExpiresAt) {
			return Principal{}, false
		}
		p = Principal{User: x.User, Kind: KindSession, TokenID: x.ID}
		if x.ExpiresAt.Sub(now) < SessionTTL-touchInterval {
			x.ExpiresAt = now.Add(SessionTTL).UTC()
			dirty = true
		}
	default:
		return Principal{}, false
	}
	d := s.activeUser(p.User)
	if d == nil {
		return Principal{}, false
	}
	p.Role = d.Role
	if dirty {
		if err := s.save(); err != nil {
			s.log.Warn("save account store failed", "err", err)
		}
	}
	return p, true
}

func (s *Store) CreateSession(user string) (token string, expiresAt time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeUser(user) == nil {
		return "", time.Time{}, apierr.ErrNotFound
	}
	id, token, hash := newToken(sessionPrefix)
	now := s.now().UTC()
	x := &session{ID: id, User: user, Hash: hash, CreatedAt: now, ExpiresAt: now.Add(SessionTTL)}
	s.data.Sessions = append(s.data.Sessions, x)
	if err := s.save(); err != nil {
		return "", time.Time{}, err
	}
	return token, x.ExpiresAt, nil
}

func (s *Store) DeleteSession(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Sessions = slices.DeleteFunc(s.data.Sessions, func(x *session) bool { return x.ID == id })
	return s.save()
}

// ttl 0で無期限
func (s *Store) CreateAPIKey(user, name string, ttl time.Duration) (APIKey, string, error) {
	if err := validateLabel(name); err != nil {
		return APIKey{}, "", err
	}
	if ttl < 0 || ttl > maxAPIKeyTTL {
		return APIKey{}, "", fmt.Errorf("expiry must be between 0 and %d days: %w", int(maxAPIKeyTTL.Hours()/24), apierr.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id, token, hash := newToken(apiKeyPrefix)
	k := &storedAPIKey{APIKey: APIKey{ID: id, User: user, Name: name, CreatedAt: s.now().UTC()}, Hash: hash}
	if ttl > 0 {
		exp := k.CreatedAt.Add(ttl)
		k.ExpiresAt = &exp
	}
	s.data.APIKeys = append(s.data.APIKeys, k)
	if err := s.save(); err != nil {
		return APIKey{}, "", err
	}
	return k.APIKey, token, nil
}

// user空は全ユーザ
func (s *Store) ListAPIKeys(user string) []APIKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []APIKey{}
	for _, k := range s.data.APIKeys {
		if user == "" || k.User == user {
			out = append(out, k.APIKey)
		}
	}
	return out
}

// user空は所有者を問わず削除
func (s *Store) DeleteAPIKey(user, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.data.APIKeys, func(k *storedAPIKey) bool { return k.ID == id && (user == "" || k.User == user) })
	if i < 0 {
		return apierr.ErrNotFound
	}
	s.data.APIKeys = slices.Delete(s.data.APIKeys, i, i+1)
	return s.save()
}

// 呼び出し側でs.mu取得済み
func (s *Store) userInfo(name string, d *userData) UserInfo {
	u := UserInfo{Name: name, Role: d.Role, Disabled: d.Disabled, CreatedAt: d.CreatedAt, Passkeys: len(d.Passkeys)}
	for _, k := range s.data.APIKeys {
		if k.User == name {
			u.APIKeys++
		}
	}
	return u
}

func (s *Store) Users() []UserInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]UserInfo, 0, len(s.data.Users))
	for name, d := range s.data.Users {
		out = append(out, s.userInfo(name, d))
	}
	slices.SortFunc(out, func(a, b UserInfo) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (s *Store) User(name string) (UserInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.data.Users[name]
	if d == nil {
		return UserInfo{}, apierr.ErrNotFound
	}
	return s.userInfo(name, d), nil
}

type UserUpdate struct {
	Role     *Role `json:"role,omitempty"`
	Disabled *bool `json:"disabled,omitempty"`
}

func (s *Store) UpdateUser(name string, u UserUpdate) (UserInfo, error) {
	if u.Role != nil {
		if _, err := ParseRole(string(*u.Role)); err != nil {
			return UserInfo{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.data.Users[name]
	if d == nil {
		return UserInfo{}, apierr.ErrNotFound
	}
	next := *d
	if u.Role != nil {
		next.Role = *u.Role
	}
	if u.Disabled != nil {
		next.Disabled = *u.Disabled
	}
	if err := s.keepAdmin(name, next.Role == RoleAdmin && !next.Disabled); err != nil {
		return UserInfo{}, err
	}
	d.Role, d.Disabled = next.Role, next.Disabled
	if err := s.save(); err != nil {
		return UserInfo{}, err
	}
	return s.userInfo(name, d), nil
}

// APIキー, セッション, 登録リンクの所有者変更
func (s *Store) RenameUser(from, to string) error {
	if err := ValidateUserName(to); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.data.Users[from]
	if d == nil {
		return apierr.ErrNotFound
	}
	if s.data.Users[to] != nil {
		return fmt.Errorf("user %q already exists: %w", to, apierr.ErrConflict)
	}
	delete(s.data.Users, from)
	s.data.Users[to] = d
	for _, k := range s.data.APIKeys {
		if k.User == from {
			k.User = to
		}
	}
	for _, x := range s.data.Sessions {
		if x.User == from {
			x.User = to
		}
	}
	for _, x := range s.data.Enrollments {
		if x.User == from {
			x.User = to
		}
	}
	return s.save()
}

// パスキー, APIキー, セッション, 登録リンクも削除
func (s *Store) DeleteUser(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Users[name] == nil {
		return apierr.ErrNotFound
	}
	if err := s.keepAdmin(name, false); err != nil {
		return err
	}
	delete(s.data.Users, name)
	s.data.APIKeys = slices.DeleteFunc(s.data.APIKeys, func(k *storedAPIKey) bool { return k.User == name })
	s.data.Sessions = slices.DeleteFunc(s.data.Sessions, func(x *session) bool { return x.User == name })
	s.data.Enrollments = slices.DeleteFunc(s.data.Enrollments, func(x *enrollment) bool { return x.User == name })
	return s.save()
}

// 呼び出し側でs.mu取得済み, 有効なadmin 0人化を防止
func (s *Store) keepAdmin(name string, stillAdmin bool) error {
	if stillAdmin {
		return nil
	}
	for other, d := range s.data.Users {
		if other != name && d.Role == RoleAdmin && !d.Disabled {
			return nil
		}
	}
	if d := s.data.Users[name]; d.Role != RoleAdmin || d.Disabled {
		return nil
	}
	return fmt.Errorf("at least one enabled admin is required: %w", apierr.ErrConflict)
}

// 呼び出し側でs.mu取得済み
func (s *Store) addEnrollment(e Enrollment) (string, Enrollment, error) {
	id, token, hash := newToken(enrollmentPrefix)
	e.ExpiresAt = s.now().Add(EnrollmentTTL).UTC()
	s.data.Enrollments = append(s.data.Enrollments, &enrollment{Enrollment: e, ID: id, Hash: hash})
	if err := s.save(); err != nil {
		return "", Enrollment{}, err
	}
	return token, e, nil
}

// 既存ユーザのパスキー追加用
func (s *Store) CreateEnrollment(user string) (string, Enrollment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.data.Users[user]
	if d == nil {
		return "", Enrollment{}, fmt.Errorf("user %q does not exist: %w", user, apierr.ErrNotFound)
	}
	return s.addEnrollment(Enrollment{User: user, Role: d.Role})
}

func (s *Store) CreateInvitation(role Role) (string, Enrollment, error) {
	if _, err := ParseRole(string(role)); err != nil {
		return "", Enrollment{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addEnrollment(Enrollment{Role: role})
}

// 呼び出し側でs.mu取得済み
func (s *Store) enrollmentIndex(token string) int {
	prefix, id, ok := parseToken(token)
	if !ok || prefix != enrollmentPrefix {
		return -1
	}
	now := s.now()
	return slices.IndexFunc(s.data.Enrollments, func(x *enrollment) bool {
		return x.ID == id && hashMatches(token, x.Hash) && now.Before(x.ExpiresAt) && (x.User == "" || s.activeUser(x.User) != nil)
	})
}

func (s *Store) Enrollment(token string) (Enrollment, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.enrollmentIndex(token)
	if i < 0 {
		return Enrollment{}, false
	}
	return s.data.Enrollments[i].Enrollment, true
}

type User struct {
	Name        string
	handle      []byte
	credentials []webauthn.Credential
}

func (u *User) WebAuthnID() []byte                         { return u.handle }
func (u *User) WebAuthnName() string                       { return u.Name }
func (u *User) WebAuthnDisplayName() string                { return u.Name }
func (u *User) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

// 呼び出し側でs.mu取得済み
func (s *Store) webauthnUser(name string, d *userData) *User {
	u := &User{Name: name, handle: d.Handle}
	for _, p := range d.Passkeys {
		u.credentials = append(u.credentials, p.Credential)
	}
	return u
}

func (s *Store) WebAuthnUser(name string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.activeUser(name)
	if d == nil {
		return nil, apierr.ErrNotFound
	}
	return s.webauthnUser(name, d), nil
}

// 招待での登録用, 保存はAddPasskey時
func (s *Store) NewUser(name string) (*User, error) {
	if err := ValidateUserName(name); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Users[name] != nil {
		return nil, fmt.Errorf("user %q already exists: %w", name, apierr.ErrConflict)
	}
	b := make([]byte, 32)
	rand.Read(b)
	return &User{Name: name, handle: b}, nil
}

// ceremony間でのuser handle受け渡し用
func NewUserWithHandle(name string, handle []byte) *User {
	return &User{Name: name, handle: handle}
}

func (s *Store) UserByHandle(handle []byte) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, d := range s.data.Users {
		if subtle.ConstantTimeCompare(d.Handle, handle) == 1 {
			if d.Disabled {
				break
			}
			return s.webauthnUser(name, d), nil
		}
	}
	return nil, apierr.ErrNotFound
}

// enrollment指定時は同時に消費, 招待時はユーザを作成
func (s *Store) AddPasskey(u *User, name string, cred webauthn.Credential, enrollmentToken string) (Passkey, error) {
	if err := validateLabel(name); err != nil {
		return Passkey{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.activeUser(u.Name)
	if enrollmentToken != "" {
		i := s.enrollmentIndex(enrollmentToken)
		if i < 0 {
			return Passkey{}, fmt.Errorf("enrollment link is invalid or expired: %w", apierr.ErrInvalid)
		}
		e := s.data.Enrollments[i]
		switch {
		case e.User == "" && s.data.Users[u.Name] != nil:
			return Passkey{}, fmt.Errorf("user %q already exists: %w", u.Name, apierr.ErrConflict)
		case e.User == "":
			d = &userData{Role: e.Role, CreatedAt: s.now().UTC(), Handle: u.handle}
			s.data.Users[u.Name] = d
		case e.User != u.Name:
			return Passkey{}, fmt.Errorf("enrollment link is invalid or expired: %w", apierr.ErrInvalid)
		}
		s.data.Enrollments = slices.Delete(s.data.Enrollments, i, i+1)
	}
	if d == nil {
		return Passkey{}, apierr.ErrNotFound
	}
	return s.appendPasskey(d, name, cred)
}

func (s *Store) HasUsers() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.data.Users) > 0
}

// ユーザ0人時のみ, adminとして作成
func (s *Store) CreateFirstUser(u *User, name string, cred webauthn.Credential) (Passkey, error) {
	if err := validateLabel(name); err != nil {
		return Passkey{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.Users) > 0 {
		return Passkey{}, fmt.Errorf("the first user is already registered, ask an admin for an invitation: %w", apierr.ErrConflict)
	}
	d := &userData{Role: RoleAdmin, CreatedAt: s.now().UTC(), Handle: u.handle}
	s.data.Users[u.Name] = d
	return s.appendPasskey(d, name, cred)
}

// 呼び出し側でs.mu取得済み
func (s *Store) appendPasskey(d *userData, name string, cred webauthn.Credential) (Passkey, error) {
	p := &storedPasskey{
		Passkey:    Passkey{ID: base64.RawURLEncoding.EncodeToString(cred.ID), Name: name, CreatedAt: s.now().UTC()},
		Credential: cred,
	}
	d.Passkeys = append(d.Passkeys, p)
	if err := s.save(); err != nil {
		return Passkey{}, err
	}
	return p.Passkey, nil
}

func (s *Store) UsePasskey(user string, cred webauthn.Credential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.data.Users[user]
	if d == nil {
		return apierr.ErrNotFound
	}
	id := base64.RawURLEncoding.EncodeToString(cred.ID)
	for _, p := range d.Passkeys {
		if p.ID == id {
			p.Credential.Authenticator = cred.Authenticator
			p.Credential.Flags = cred.Flags
			t := s.now().UTC()
			p.LastUsedAt = &t
			return s.save()
		}
	}
	return apierr.ErrNotFound
}

func (s *Store) ListPasskeys(user string) []Passkey {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Passkey{}
	if d := s.data.Users[user]; d != nil {
		for _, p := range d.Passkeys {
			out = append(out, p.Passkey)
		}
	}
	return out
}

// keepLast時は最後の1件を削除不可
func (s *Store) DeletePasskey(user, id string, keepLast bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.data.Users[user]
	if d == nil {
		return apierr.ErrNotFound
	}
	i := slices.IndexFunc(d.Passkeys, func(p *storedPasskey) bool { return p.ID == id })
	if i < 0 {
		return apierr.ErrNotFound
	}
	if keepLast && len(d.Passkeys) == 1 {
		return fmt.Errorf("cannot delete the last passkey: %w", apierr.ErrConflict)
	}
	d.Passkeys = slices.Delete(d.Passkeys, i, i+1)
	return s.save()
}

func validateLabel(name string) error {
	if name == "" {
		return fmt.Errorf("name is required: %w", apierr.ErrInvalid)
	}
	return ValidateLabel(name)
}

const maxLabelLength = 64

// VM名, APIキー名, パスキー名共通
func ValidateLabel(name string) error {
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxLabelLength {
		return fmt.Errorf("name must be valid UTF-8 of at most %d characters: %w", maxLabelLength, apierr.ErrInvalid)
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("name must not have leading or trailing whitespace: %w", apierr.ErrInvalid)
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("name must not contain control characters: %w", apierr.ErrInvalid)
	}
	return nil
}
