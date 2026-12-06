package api

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/chan-mai/sandbox/orchestrator/internal/account"
)

const (
	ceremonyTTL   = 5 * time.Minute
	maxCeremonies = 1000
)

type ceremony struct {
	session webauthn.SessionData
	login   bool
	// 登録対象のユーザ, サインイン時は空
	user       string
	handle     []byte
	enrollment string
	// ユーザ0人時の登録
	setup   bool
	expires time.Time
}

type passkeys struct {
	wa     *webauthn.WebAuthn
	origin string

	mu         sync.Mutex
	ceremonies map[string]*ceremony
}

// RP IDはWebUIのオリジンのホスト名
func newPasskeys(origin string) (*passkeys, error) {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("SANDBOX_WEBAUTHN_ORIGIN must be set to an origin such as https://sandbox.example.com, got %q", origin)
	}
	origin = u.Scheme + "://" + u.Host
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          u.Hostname(),
		RPDisplayName: "Sandbox",
		RPOrigins:     []string{origin},
	})
	if err != nil {
		return nil, err
	}
	return &passkeys{wa: wa, origin: origin, ceremonies: map[string]*ceremony{}}, nil
}

func (p *passkeys) put(c *ceremony) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for id, x := range p.ceremonies {
		if now.After(x.expires) {
			delete(p.ceremonies, id)
		}
	}
	if len(p.ceremonies) >= maxCeremonies {
		return "", fmt.Errorf("too many pending passkey requests, retry later")
	}
	b := make([]byte, 16)
	rand.Read(b)
	id := base64.RawURLEncoding.EncodeToString(b)
	c.expires = now.Add(ceremonyTTL)
	p.ceremonies[id] = c
	return id, nil
}

// 取得時に削除, 再利用不可
func (p *passkeys) take(id string, login bool) (*ceremony, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.ceremonies[id]
	delete(p.ceremonies, id)
	if !ok || c.login != login || time.Now().After(c.expires) {
		return nil, false
	}
	return c, true
}

type optionsResponse struct {
	Ceremony string `json:"ceremony"`
	Options  any    `json:"options"`
}

type credentialRequest struct {
	Ceremony   string          `json:"ceremony"`
	Credential json.RawMessage `json:"credential"`
	// パスキーの表示名, 登録時のみ
	Name string `json:"name,omitempty"`
}

type sessionResponse struct {
	Token     string       `json:"token"`
	ExpiresAt time.Time    `json:"expires_at"`
	User      string       `json:"user"`
	Role      account.Role `json:"role"`
}

func (s *Server) loginOptions(w http.ResponseWriter, r *http.Request) {
	assertion, session, err := s.passkeys.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		s.writeError(w, err)
		return
	}
	id, err := s.passkeys.put(&ceremony{session: *session, login: true})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, errorBody(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, optionsResponse{Ceremony: id, Options: assertion.Response})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req credentialRequest
	if !decodeBody(w, r, &req) {
		return
	}
	c, ok := s.passkeys.take(req.Ceremony, true)
	if !ok {
		writeJSON(w, http.StatusBadRequest, errorBody("sign-in request expired, try again"))
		return
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(req.Credential)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody("invalid credential: "+err.Error()))
		return
	}
	user, cred, err := s.passkeys.wa.ValidatePasskeyLogin(func(_, handle []byte) (webauthn.User, error) {
		return s.accounts.UserByHandle(handle)
	}, c.session, parsed)
	if err != nil {
		s.log.Info("passkey sign-in failed", "err", err)
		writeJSON(w, http.StatusUnauthorized, errorBody("passkey is not registered or not allowed to sign in"))
		return
	}
	name := user.(*account.User).Name
	if err := s.accounts.UsePasskey(name, *cred); err != nil {
		s.writeError(w, err)
		return
	}
	s.respondSession(w, name)
}

func (s *Server) respondSession(w http.ResponseWriter, user string) {
	token, exp, err := s.accounts.CreateSession(user)
	if err != nil {
		s.writeError(w, err)
		return
	}
	role, _ := s.accounts.Role(user)
	s.log.Info("signed in", "user", user)
	writeJSON(w, http.StatusOK, sessionResponse{Token: token, ExpiresAt: exp, User: user, Role: role})
}

func (s *Server) beginRegistration(w http.ResponseWriter, u *account.User, enrollment string, setup bool) {
	creation, session, err := s.passkeys.wa.BeginRegistration(u,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		}),
		webauthn.WithExclusions(webauthn.Credentials(u.WebAuthnCredentials()).CredentialDescriptors()),
	)
	if err != nil {
		s.writeError(w, err)
		return
	}
	id, err := s.passkeys.put(&ceremony{session: *session, user: u.Name, handle: u.WebAuthnID(), enrollment: enrollment, setup: setup})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, errorBody(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, optionsResponse{Ceremony: id, Options: creation.Response})
}

// 検証失敗時はエラー応答済み
func (s *Server) finishRegistration(w http.ResponseWriter, req credentialRequest, c *ceremony) (account.Passkey, bool) {
	u := account.NewUserWithHandle(c.user, c.handle)
	parsed, err := protocol.ParseCredentialCreationResponseBytes(req.Credential)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody("invalid credential: "+err.Error()))
		return account.Passkey{}, false
	}
	cred, err := s.passkeys.wa.CreateCredential(u, c.session, parsed)
	if err != nil {
		s.log.Info("passkey registration failed", "user", c.user, "err", err)
		writeJSON(w, http.StatusBadRequest, errorBody("passkey verification failed"))
		return account.Passkey{}, false
	}
	name := req.Name
	if name == "" {
		name = "Passkey"
	}
	var pk account.Passkey
	if c.setup {
		pk, err = s.accounts.CreateFirstUser(u, name, *cred)
	} else {
		pk, err = s.accounts.AddPasskey(u, name, *cred, c.enrollment)
	}
	if err != nil {
		s.writeError(w, err)
		return account.Passkey{}, false
	}
	s.log.Info("passkey registered", "user", c.user, "passkey", pk.ID)
	return pk, true
}

type enrollOptionsRequest struct {
	// 空はユーザ0人時の最初の登録
	Token string `json:"token,omitempty"`
	// 招待時のみ, 登録するユーザ名
	User string `json:"user,omitempty"`
}

func (s *Server) enrollment(w http.ResponseWriter, r *http.Request) {
	var req enrollOptionsRequest
	if !decodeBody(w, r, &req) {
		return
	}
	e, ok := s.accounts.Enrollment(req.Token)
	if !ok {
		writeJSON(w, http.StatusBadRequest, errorBody("enrollment link is invalid or expired"))
		return
	}
	writeJSON(w, http.StatusOK, e)
}

type setupResponse struct {
	Required bool `json:"required"`
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, setupResponse{Required: !s.accounts.HasUsers()})
}

func (s *Server) newUser(name string) (*account.User, error) {
	u, err := s.accounts.NewUser(name)
	if err != nil {
		return nil, err
	}
	return u, s.checkNameFree(name)
}

func (s *Server) enrollOptions(w http.ResponseWriter, r *http.Request) {
	var req enrollOptionsRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Token == "" {
		if s.accounts.HasUsers() {
			writeJSON(w, http.StatusBadRequest, errorBody("enrollment link is required, ask an admin for an invitation"))
			return
		}
		u, err := s.newUser(req.User)
		if err != nil {
			s.writeError(w, err)
			return
		}
		s.beginRegistration(w, u, "", true)
		return
	}
	e, ok := s.accounts.Enrollment(req.Token)
	if !ok {
		writeJSON(w, http.StatusBadRequest, errorBody("enrollment link is invalid or expired"))
		return
	}
	var (
		u   *account.User
		err error
	)
	if e.User == "" {
		u, err = s.newUser(req.User)
	} else {
		u, err = s.accounts.WebAuthnUser(e.User)
	}
	if err != nil {
		s.writeError(w, err)
		return
	}
	s.beginRegistration(w, u, req.Token, false)
}

// 登録完了後はそのままサインイン
func (s *Server) enroll(w http.ResponseWriter, r *http.Request) {
	var req credentialRequest
	if !decodeBody(w, r, &req) {
		return
	}
	c, ok := s.passkeys.take(req.Ceremony, false)
	if !ok || (c.enrollment == "" && !c.setup) {
		writeJSON(w, http.StatusBadRequest, errorBody("registration request expired, try again"))
		return
	}
	if _, ok := s.finishRegistration(w, req, c); ok {
		s.respondSession(w, c.user)
	}
}

func (s *Server) addPasskeyOptions(w http.ResponseWriter, r *http.Request) {
	u, err := s.accounts.WebAuthnUser(principalOf(r).User)
	if err != nil {
		s.writeError(w, err)
		return
	}
	s.beginRegistration(w, u, "", false)
}

func (s *Server) addPasskey(w http.ResponseWriter, r *http.Request) {
	var req credentialRequest
	if !decodeBody(w, r, &req) {
		return
	}
	c, ok := s.passkeys.take(req.Ceremony, false)
	if !ok || c.enrollment != "" || c.setup || c.user != principalOf(r).User {
		writeJSON(w, http.StatusBadRequest, errorBody("registration request expired, try again"))
		return
	}
	if pk, ok := s.finishRegistration(w, req, c); ok {
		writeJSON(w, http.StatusCreated, pk)
	}
}
