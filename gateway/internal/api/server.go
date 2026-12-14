package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/chan-mai/sandbox/gateway/internal/account"
	"github.com/chan-mai/sandbox/gateway/internal/apierr"
	"github.com/chan-mai/sandbox/gateway/internal/cluster"
)

// ゲストのvsockポート
const (
	CDPPort     = 9222
	DesktopPort = 8080
	AgentPort   = 10001
)

const (
	dialVsock = "vsock"
	dialTCP   = "tcp"
)

type Backend interface {
	ListVMs(ctx context.Context) []cluster.VM
	GetVM(ctx context.Context, id string, probe bool) (cluster.VM, error)
	CreateVM(ctx context.Context, req cluster.CreateRequest, q url.Values) (cluster.VM, error)
	Restore(ctx context.Context, snapID string, req cluster.CreateRequest, q url.Values) (cluster.VM, error)
	VMAction(ctx context.Context, id, action string, q url.Values) (cluster.VM, error)
	RenameVM(ctx context.Context, id, name string) (cluster.VM, error)
	UpdateEnv(ctx context.Context, id string, env map[string]*string, replace bool) (cluster.VM, error)
	UpdateEgress(ctx context.Context, id string, policy json.RawMessage) error
	EgressLogs(ctx context.Context, id string, limit int) ([]json.RawMessage, error)
	AttachEgressPolicy(ctx context.Context, vmID, owner, policyID string) error
	ListEgressPolicies(owner func(string) bool, withPresets bool) []cluster.EgressPolicy
	GetEgressPolicy(owner, id string) (cluster.EgressPolicy, error)
	CreateEgressPolicy(ctx context.Context, owner, name string, policy json.RawMessage) (cluster.EgressPolicy, error)
	UpdateEgressPolicy(ctx context.Context, owner, id, name string, policy json.RawMessage) (cluster.EgressPolicy, error)
	DeleteEgressPolicy(ctx context.Context, owner, id string) error
	DeleteVM(ctx context.Context, id string) error
	CreateSnapshot(ctx context.Context, vmID string) (cluster.Snapshot, error)
	ListSnapshots(ctx context.Context) []cluster.Snapshot
	GetSnapshot(ctx context.Context, id string) (cluster.Snapshot, error)
	DeleteSnapshot(ctx context.Context, id string) error
	Images(ctx context.Context) []map[string]any
	DialVM(ctx context.Context, vmID, transport string, port int) (net.Conn, error)
	HasOwner(owner string) bool
	RenameOwner(ctx context.Context, from, to string) error
	DeleteOwner(ctx context.Context, owner string) error
	Nodes() []cluster.NodeView
	AddNode(name string) (cluster.AddedNode, error)
	JoinToken(id string) (cluster.JoinToken, error)
	DeleteNode(id string) error
}

type Server struct {
	b        Backend
	auth     *Auth
	accounts *account.Store
	passkeys *passkeys
	log      *slog.Logger
	// 空でポートのプレビュー無効
	previewDomain string
	// nilでリクエストのスキーム, Hostを使用
	publicURL *url.URL
}

type Options struct {
	WebAuthnOrigin string
	// 空でポートのプレビュー無効
	PreviewDomain string
	// ブラウザ向けURLのオリジン, 空でリクエストから決定
	PublicURL string
}

func New(b Backend, auth *Auth, accounts *account.Store, log *slog.Logger, opts Options) (*Server, error) {
	pk, err := newPasskeys(opts.WebAuthnOrigin)
	if err != nil {
		return nil, err
	}
	public, err := parsePublicURL(opts.PublicURL)
	if err != nil {
		return nil, err
	}
	return &Server{b: b, auth: auth, accounts: accounts, passkeys: pk, log: log, previewDomain: strings.ToLower(strings.Trim(opts.PreviewDomain, ".")), publicURL: public}, nil
}

func parsePublicURL(v string) (*url.URL, error) {
	if v == "" {
		return nil, nil
	}
	// 認証情報のログ出力防止, エラーへ設定値含めない
	u, err := url.Parse(v)
	switch {
	case err != nil:
		return nil, errors.New("-public-url is not a valid URL")
	case u.Scheme != "https" && u.Scheme != "http":
		return nil, errors.New("-public-url must use http or https")
	case u.User != nil:
		return nil, errors.New("-public-url must not contain user info")
	case (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "":
		return nil, errors.New("-public-url must not contain a path, query or fragment")
	case !validPublicHost(u.Host):
		return nil, errors.New("-public-url must have a valid host and port")
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}

func validPublicHost(host string) bool {
	name, port := host, ""
	if strings.HasPrefix(host, "[") {
		end := strings.Index(host, "]")
		if end < 0 {
			return false
		}
		addr, err := netip.ParseAddr(host[1:end])
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return false
		}
		if rest := host[end+1:]; rest != "" {
			p, ok := strings.CutPrefix(rest, ":")
			return ok && validPublicPort(p)
		}
		return true
	}
	if i := strings.LastIndex(host, ":"); i >= 0 {
		name, port = host[:i], host[i+1:]
		if !validPublicPort(port) {
			return false
		}
	}
	return name != "" && !strings.ContainsAny(name, ":[]")
}

// 符号付き数値を除外
func validPublicPort(p string) bool {
	if p == "" || strings.Trim(p, "0123456789") != "" {
		return false
	}
	_, ok := parsePort(p)
	return ok
}

// ブラウザ向けURLのスキーム, Host
func (s *Server) publicOrigin(r *http.Request) (string, string) {
	if s.publicURL != nil {
		return s.publicURL.Scheme, s.publicURL.Host
	}
	return scheme(r, "http"), r.Host
}

func (s *Server) Handler() http.Handler {
	user := func(h http.HandlerFunc) http.Handler { return s.authenticate(h) }
	session := func(h http.HandlerFunc) http.Handler { return s.authenticate(requireSession(h)) }
	admin := func(h http.HandlerFunc) http.Handler { return s.authenticate(requireAdmin(h)) }
	adminSession := func(h http.HandlerFunc) http.Handler { return s.authenticate(requireAdmin(requireSession(h))) }

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /v1/auth/passkey/login/options", s.loginOptions)
	mux.HandleFunc("POST /v1/auth/passkey/login", s.login)
	mux.HandleFunc("GET /v1/auth/setup", s.setup)
	mux.HandleFunc("POST /v1/auth/passkey/enrollment", s.enrollment)
	mux.HandleFunc("POST /v1/auth/passkey/enroll/options", s.enrollOptions)
	mux.HandleFunc("POST /v1/auth/passkey/enroll", s.enroll)
	mux.Handle("POST /v1/auth/logout", session(s.logout))

	mux.Handle("GET /v1/me", user(s.me))
	mux.Handle("PATCH /v1/me", session(s.renameSelf))
	mux.Handle("GET /v1/me/passkeys", user(s.listPasskeys(false)))
	mux.Handle("POST /v1/me/passkeys/options", session(s.addPasskeyOptions))
	mux.Handle("POST /v1/me/passkeys", session(s.addPasskey))
	mux.Handle("DELETE /v1/me/passkeys/{id}", session(s.deletePasskey(false)))
	mux.Handle("GET /v1/api-keys", user(s.listAPIKeys(false)))
	mux.Handle("POST /v1/api-keys", session(s.createAPIKey))
	mux.Handle("DELETE /v1/api-keys/{id}", user(s.deleteAPIKey(false)))

	// 通常のAPIは自分の所有分のみ, adminも同じ
	mux.Handle("POST /v1/vms", user(s.createVM))
	mux.Handle("POST /v1/snapshots/{id}/restore", user(s.restoreSnapshot))
	mux.Handle("GET /v1/egress-policies", user(s.listEgressPolicies(false)))
	mux.Handle("POST /v1/egress-policies", user(s.createEgressPolicy))
	mux.Handle("GET /v1/egress-policies/{id}", user(s.getEgressPolicy))
	mux.Handle("PUT /v1/egress-policies/{id}", user(s.updateEgressPolicy))
	mux.Handle("DELETE /v1/egress-policies/{id}", user(s.deleteEgressPolicy))
	mux.Handle("GET /v1/images", user(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.b.Images(r.Context()))
	}))
	s.resourceRoutes(mux, "/v1", user, false)

	s.resourceRoutes(mux, "/v1/admin", admin, true)
	mux.Handle("GET /v1/admin/users", admin(s.listUsers))
	mux.Handle("POST /v1/admin/invitations", adminSession(s.createInvitation))
	mux.Handle("GET /v1/admin/users/{name}", admin(s.getUser))
	mux.Handle("PATCH /v1/admin/users/{name}", adminSession(s.updateUser))
	mux.Handle("DELETE /v1/admin/users/{name}", adminSession(s.deleteUser))
	mux.Handle("POST /v1/admin/users/{name}/enrollments", adminSession(s.createEnrollment))
	mux.Handle("GET /v1/admin/users/{name}/passkeys", admin(s.listPasskeys(true)))
	mux.Handle("DELETE /v1/admin/users/{name}/passkeys/{id}", admin(s.deletePasskey(true)))
	mux.Handle("GET /v1/admin/api-keys", admin(s.listAPIKeys(true)))
	mux.Handle("DELETE /v1/admin/api-keys/{id}", admin(s.deleteAPIKey(true)))
	mux.Handle("GET /v1/admin/egress-policies", admin(s.listEgressPolicies(true)))
	mux.Handle("GET /v1/admin/nodes", admin(s.listNodes))
	mux.Handle("POST /v1/admin/nodes", adminSession(s.addNode))
	mux.Handle("POST /v1/admin/nodes/{id}/join-token", adminSession(s.createJoinToken))
	mux.Handle("DELETE /v1/admin/nodes/{id}", adminSession(s.deleteNode))

	// 認証はVM, スコープ単位のアクセストークン
	mux.HandleFunc("/vms/{id}/desktop/", s.proxyVM("desktop", ScopeDesktop, DesktopPort))
	mux.HandleFunc("/vms/{id}/cdp/", s.proxyVM("cdp", ScopeCDP, CDPPort))
	mux.HandleFunc("/vms/{id}/agent/", s.proxyVM("agent", ScopeAgent, AgentPort))
	return s.logRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, port, ok := s.previewTarget(r.Host); ok {
			s.proxyPreview(w, r, id, port)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

// adminは所有者を問わず対象
func (s *Server) resourceRoutes(mux *http.ServeMux, prefix string, wrap func(http.HandlerFunc) http.Handler, admin bool) {
	mux.Handle("GET "+prefix+"/vms", wrap(s.listVMs(admin)))
	mux.Handle("GET "+prefix+"/vms/{id}", wrap(s.getVM(admin)))
	mux.Handle("PATCH "+prefix+"/vms/{id}", wrap(s.renameVM(admin)))
	mux.Handle("DELETE "+prefix+"/vms/{id}", wrap(s.deleteVM(admin)))
	for _, action := range []string{"start", "stop", "pause", "resume", "hibernate"} {
		mux.Handle("POST "+prefix+"/vms/{id}/"+action, wrap(s.vmAction(admin, action)))
	}
	mux.Handle("POST "+prefix+"/vms/{id}/access", wrap(s.createAccess(admin)))
	mux.Handle("POST "+prefix+"/vms/{id}/ports/{port}/access", wrap(s.createPortAccess(admin)))
	mux.Handle("POST "+prefix+"/vms/{id}/snapshots", wrap(s.createSnapshot(admin)))
	mux.Handle("PUT "+prefix+"/vms/{id}/env", wrap(s.updateEnv(admin, true)))
	mux.Handle("PATCH "+prefix+"/vms/{id}/env", wrap(s.updateEnv(admin, false)))
	mux.Handle("PUT "+prefix+"/vms/{id}/egress", wrap(s.updateEgress(admin)))
	mux.Handle("PUT "+prefix+"/vms/{id}/egress-policy", wrap(s.attachEgressPolicy(admin)))
	mux.Handle("GET "+prefix+"/vms/{id}/egress/logs", wrap(s.egressLogs(admin)))
	mux.Handle("GET "+prefix+"/snapshots", wrap(s.listSnapshots(admin)))
	mux.Handle("GET "+prefix+"/snapshots/{id}", wrap(s.getSnapshot(admin)))
	mux.Handle("DELETE "+prefix+"/snapshots/{id}", wrap(s.deleteSnapshot(admin)))
}

// 所有者以外には404, 応答済み時はfalse
func (s *Server) lookupVM(w http.ResponseWriter, r *http.Request, admin, probe bool) (cluster.VM, bool) {
	vm, err := s.b.GetVM(r.Context(), r.PathValue("id"), probe)
	if err == nil && !admin && vm.Owner != principalOf(r).User {
		err = apierr.ErrNotFound
	}
	if err != nil {
		s.writeError(w, err)
		return cluster.VM{}, false
	}
	if admin && r.Method != http.MethodGet {
		s.logAdmin(r, vm.Owner)
	}
	return vm, true
}

func (s *Server) lookupSnapshot(w http.ResponseWriter, r *http.Request, admin bool) (cluster.Snapshot, bool) {
	snap, err := s.b.GetSnapshot(r.Context(), r.PathValue("id"))
	if err == nil && !admin && snap.Owner != principalOf(r).User {
		err = apierr.ErrNotFound
	}
	if err != nil {
		s.writeError(w, err)
		return cluster.Snapshot{}, false
	}
	if admin && r.Method != http.MethodGet {
		s.logAdmin(r, snap.Owner)
	}
	return snap, true
}

type createRequest struct {
	VCPUs       *int   `json:"vcpus"`
	MemoryMiB   *int   `json:"memory_mib"`
	IdleTimeout *int   `json:"idle_timeout"`
	Name        string `json:"name"`
	// 検証はorchestrator, 省略時は全通信拒否
	Egress json.RawMessage `json:"egress"`
	// プリセット, 保存済みポリシのID
	EgressPolicy string `json:"egress_policy"`
	// 検証はorchestrator
	Env map[string]string `json:"env"`
}

func (s *Server) decodeCreate(w http.ResponseWriter, r *http.Request) (cluster.CreateRequest, bool) {
	var req createRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, errorBody("invalid request body: "+err.Error()))
		return cluster.CreateRequest{}, false
	}
	if err := account.ValidateLabel(req.Name); req.Name != "" && err != nil {
		s.writeError(w, err)
		return cluster.CreateRequest{}, false
	}
	return cluster.CreateRequest{VCPUs: req.VCPUs, MemoryMiB: req.MemoryMiB, IdleTimeout: req.IdleTimeout, Name: req.Name, Owner: principalOf(r).User, Egress: req.Egress, EgressPolicy: req.EgressPolicy, Env: req.Env}, true
}

func waitQuery(r *http.Request) url.Values {
	q := url.Values{}
	for _, k := range []string{"wait", "timeout"} {
		if v := r.URL.Query().Get(k); v != "" {
			q.Set(k, v)
		}
	}
	return q
}

func (s *Server) createVM(w http.ResponseWriter, r *http.Request) {
	req, ok := s.decodeCreate(w, r)
	if !ok {
		return
	}
	vm, err := s.b.CreateVM(r.Context(), req, waitQuery(r))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, vm)
}

func (s *Server) restoreSnapshot(w http.ResponseWriter, r *http.Request) {
	req, ok := s.decodeCreate(w, r)
	if !ok {
		return
	}
	if req.VCPUs != nil || req.MemoryMiB != nil {
		writeJSON(w, http.StatusBadRequest, errorBody("shape cannot be changed when restoring a snapshot"))
		return
	}
	if _, ok := s.lookupSnapshot(w, r, false); !ok {
		return
	}
	vm, err := s.b.Restore(r.Context(), r.PathValue("id"), req, waitQuery(r))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, vm)
}

// admin時は?owner=, ?node=の一致のみ
func filterOf(r *http.Request, admin bool) func(owner, node string) bool {
	if !admin {
		user := principalOf(r).User
		return func(owner, _ string) bool { return owner == user }
	}
	q := r.URL.Query()
	wantOwner, byOwner := q["owner"]
	wantNode, byNode := q["node"]
	return func(owner, node string) bool {
		return (!byOwner || owner == wantOwner[0]) && (!byNode || node == wantNode[0])
	}
}

func (s *Server) listVMs(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		match := filterOf(r, admin)
		out := []cluster.VM{}
		for _, vm := range s.b.ListVMs(r.Context()) {
			if match(vm.Owner, vm.Node) {
				out = append(out, vm)
			}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *Server) getVM(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if vm, ok := s.lookupVM(w, r, admin, true); ok {
			writeJSON(w, http.StatusOK, vm)
		}
	}
}

func (s *Server) deleteVM(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.lookupVM(w, r, admin, false); !ok {
			return
		}
		if err := s.b.DeleteVM(r.Context(), r.PathValue("id")); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) renameVM(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name *string `json:"name"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		if req.Name == nil {
			writeJSON(w, http.StatusBadRequest, errorBody("name is required"))
			return
		}
		if err := account.ValidateLabel(*req.Name); err != nil {
			s.writeError(w, err)
			return
		}
		if _, ok := s.lookupVM(w, r, admin, false); !ok {
			return
		}
		vm, err := s.b.RenameVM(r.Context(), r.PathValue("id"), *req.Name)
		if err != nil {
			s.writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, vm)
	}
}

func (s *Server) vmAction(admin bool, action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.lookupVM(w, r, admin, false); !ok {
			return
		}
		q := url.Values{}
		if action == "start" {
			q = waitQuery(r)
		}
		vm, err := s.b.VMAction(r.Context(), r.PathValue("id"), action, q)
		if err != nil {
			s.writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, vm)
	}
}

// replace時は全体を置換, 以外はnullで削除
func (s *Server) updateEnv(admin, replace bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Env map[string]*string `json:"env"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		if req.Env == nil {
			writeJSON(w, http.StatusBadRequest, errorBody("env is required"))
			return
		}
		if _, ok := s.lookupVM(w, r, admin, false); !ok {
			return
		}
		vm, err := s.b.UpdateEnv(r.Context(), r.PathValue("id"), req.Env, replace)
		if err != nil {
			s.writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, vm)
	}
}

// nullで全通信拒否
func (s *Server) updateEgress(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil || !json.Valid(body) {
			writeJSON(w, http.StatusBadRequest, errorBody("request body must be an egress policy or null"))
			return
		}
		if _, ok := s.lookupVM(w, r, admin, false); !ok {
			return
		}
		if err := s.b.UpdateEgress(r.Context(), r.PathValue("id"), body); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) egressLogs(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := 0
		if v := r.URL.Query().Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				writeJSON(w, http.StatusBadRequest, errorBody("limit must be a positive integer"))
				return
			}
			limit = n
		}
		if _, ok := s.lookupVM(w, r, admin, false); !ok {
			return
		}
		logs, err := s.b.EgressLogs(r.Context(), r.PathValue("id"), limit)
		if err != nil {
			s.writeError(w, err)
			return
		}
		if logs == nil {
			logs = []json.RawMessage{}
		}
		writeJSON(w, http.StatusOK, logs)
	}
}

// 所有者はVMの所有者
func (s *Server) createSnapshot(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.lookupVM(w, r, admin, false); !ok {
			return
		}
		snap, err := s.b.CreateSnapshot(r.Context(), r.PathValue("id"))
		if err != nil {
			s.writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, snap)
	}
}

func (s *Server) listSnapshots(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		match := filterOf(r, admin)
		out := []cluster.Snapshot{}
		for _, snap := range s.b.ListSnapshots(r.Context()) {
			if match(snap.Owner, snap.Node) {
				out = append(out, snap)
			}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *Server) getSnapshot(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if snap, ok := s.lookupSnapshot(w, r, admin); ok {
			writeJSON(w, http.StatusOK, snap)
		}
	}
}

func (s *Server) deleteSnapshot(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.lookupSnapshot(w, r, admin); !ok {
			return
		}
		if err := s.b.DeleteSnapshot(r.Context(), r.PathValue("id")); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) writeError(w http.ResponseWriter, err error) {
	var se *cluster.StatusError
	if errors.As(err, &se) {
		if se.RetryAfter != "" {
			w.Header().Set("Retry-After", se.RetryAfter)
		}
		writeJSON(w, se.Code, errorBody(se.Message))
		return
	}
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, apierr.ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, apierr.ErrConflict):
		code = http.StatusConflict
	case errors.Is(err, apierr.ErrInvalid):
		code = http.StatusBadRequest
	case errors.Is(err, apierr.ErrNoCapacity), errors.Is(err, apierr.ErrUnavailable):
		code = http.StatusServiceUnavailable
	case errors.Is(err, context.DeadlineExceeded):
		code = http.StatusGatewayTimeout
	}
	if code == http.StatusInternalServerError {
		s.log.Error("request failed", "err", err)
	}
	writeJSON(w, code, errorBody(err.Error()))
}

func errorBody(msg string) map[string]string {
	return map[string]string{"error": msg}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.code = code
	r.ResponseWriter.WriteHeader(code)
}

// WebSocket中継時のHijack用
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(rec, r)
		if r.URL.Path == "/healthz" && rec.code == http.StatusOK {
			return
		}
		s.log.Info("http", "method", r.Method, "path", r.URL.Path, "status", rec.code, "elapsed", time.Since(start))
	})
}
