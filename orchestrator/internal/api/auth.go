package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	accessQueryParam = "access_token"
	accessCookie     = "sbx_access"
	defaultAccessTTL = time.Hour
	maxAccessTTL     = 24 * time.Hour
)

type Auth struct {
	apiToken  []byte
	accessKey []byte
}

// 不在時は生成
func LoadAuth(path string) (*Auth, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		b := make([]byte, 32)
		rand.Read(b)
		data = []byte(hex.EncodeToString(b) + "\n")
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(string(data))
	if len(token) < 32 {
		return nil, fmt.Errorf("api token in %s is shorter than 32 characters", path)
	}
	// APIトークン変更時は発行済みアクセストークン失効
	key := hmac.New(sha256.New, []byte(token))
	key.Write([]byte("sandbox access token"))
	return &Auth{apiToken: []byte(token), accessKey: key.Sum(nil)}, nil
}

func bearer(r *http.Request) string {
	v := r.Header.Get("Authorization")
	if t, ok := strings.CutPrefix(v, "Bearer "); ok {
		return strings.TrimSpace(t)
	}
	return ""
}

func (a *Auth) isAPIToken(t string) bool {
	return t != "" && subtle.ConstantTimeCompare([]byte(t), a.apiToken) == 1
}

func (a *Auth) requireAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.isAPIToken(bearer(r)) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sandbox"`)
			writeJSON(w, http.StatusUnauthorized, errorBody("missing or invalid api token"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

type Scope uint8

const (
	ScopeDesktop Scope = 1 << iota
	ScopeCDP
	ScopeAgent
	ScopePreview
	scopeAll = ScopeDesktop | ScopeCDP | ScopeAgent | ScopePreview
)

var scopeNames = []struct {
	name  string
	scope Scope
}{
	{"desktop", ScopeDesktop},
	{"cdp", ScopeCDP},
	{"agent", ScopeAgent},
	{"preview", ScopePreview},
}

// カンマ区切り, 空は全スコープ
func ParseScopes(v string) (Scope, error) {
	if v == "" {
		return scopeAll, nil
	}
	var s Scope
	for _, name := range strings.Split(v, ",") {
		sc := scopeByName(strings.TrimSpace(name))
		if sc == 0 {
			return 0, fmt.Errorf("unknown scope %q", strings.TrimSpace(name))
		}
		s |= sc
	}
	return s, nil
}

func scopeByName(name string) Scope {
	for _, n := range scopeNames {
		if n.name == name {
			return n.scope
		}
	}
	return 0
}

func (s Scope) Names() []string {
	names := []string{}
	for _, n := range scopeNames {
		if s&n.scope != 0 {
			names = append(names, n.name)
		}
	}
	return names
}

func (a *Auth) sign(vmID string, exp int64, scope Scope) string {
	m := hmac.New(sha256.New, a.accessKey)
	fmt.Fprintf(m, "%s\n%d\n%d", vmID, exp, scope)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// 形式: <有効期限unix秒>.<スコープ>.<HMAC>, VM ID単位で有効
func (a *Auth) IssueAccess(vmID string, scope Scope, ttl time.Duration, now time.Time) (string, time.Time) {
	exp := now.Add(ttl).Truncate(time.Second)
	return strconv.FormatInt(exp.Unix(), 10) + "." + strconv.Itoa(int(scope)) + "." + a.sign(vmID, exp.Unix(), scope), exp
}

// 不正, 期限切れ時は0
func (a *Auth) verifyAccess(vmID, token string, now time.Time) Scope {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || now.Unix() >= exp {
		return 0
	}
	n, err := strconv.ParseUint(parts[1], 10, 8)
	scope := Scope(n)
	if err != nil || scope == 0 || scope&^scopeAll != 0 {
		return 0
	}
	if !hmac.Equal([]byte(parts[2]), []byte(a.sign(vmID, exp, scope))) {
		return 0
	}
	return scope
}
