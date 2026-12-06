package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/chan-mai/sandbox/orchestrator/internal/account"
	"github.com/chan-mai/sandbox/orchestrator/internal/sandbox"
)

const defaultReadyTimeout = 120 * time.Second

type Server struct {
	m        *sandbox.Manager
	auth     *Auth
	accounts *account.Store
	passkeys *passkeys
	// 削除済みユーザのVM, スナップショット残存判定
	ownerInUse func(string) bool
	log        *slog.Logger
	// 空でポートのプレビュー無効
	previewDomain string
}

type Options struct {
	WebAuthnOrigin string
	// 空でポートのプレビュー無効
	PreviewDomain string
}

func New(m *sandbox.Manager, auth *Auth, accounts *account.Store, log *slog.Logger, opts Options) (*Server, error) {
	pk, err := newPasskeys(opts.WebAuthnOrigin)
	if err != nil {
		return nil, err
	}
	s := &Server{m: m, auth: auth, accounts: accounts, passkeys: pk, log: log, previewDomain: strings.ToLower(strings.Trim(opts.PreviewDomain, "."))}
	s.ownerInUse = func(string) bool { return false }
	if m != nil {
		s.ownerInUse = m.HasOwner
	}
	return s, nil
}

func (s *Server) Handler() http.Handler {
	user := func(h http.HandlerFunc) http.Handler { return s.authenticate(h) }
	session := func(h http.HandlerFunc) http.Handler { return s.authenticate(requireSession(h)) }
	admin := func(h http.HandlerFunc) http.Handler { return s.authenticate(requireAdmin(h)) }
	adminSession := func(h http.HandlerFunc) http.Handler { return s.authenticate(requireAdmin(requireSession(h))) }

	mux := http.NewServeMux()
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
	mux.Handle("GET /v1/images", user(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.m.ListImages())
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

	// 認証はVM, スコープ単位のアクセストークン
	mux.HandleFunc("/vms/{id}/desktop/", s.proxyVM("desktop", ScopeDesktop, sandbox.DesktopPort))
	mux.HandleFunc("/vms/{id}/cdp/", s.proxyVM("cdp", ScopeCDP, sandbox.CDPPort))
	mux.HandleFunc("/vms/{id}/agent/", s.proxyVM("agent", ScopeAgent, sandbox.AgentPort))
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
	mux.Handle("DELETE "+prefix+"/vms/{id}", wrap(s.deleteVM(admin)))
	mux.Handle("POST "+prefix+"/vms/{id}/start", wrap(s.startVM(admin)))
	mux.Handle("POST "+prefix+"/vms/{id}/stop", wrap(s.vmAction(admin, s.m.Stop)))
	mux.Handle("POST "+prefix+"/vms/{id}/pause", wrap(s.vmAction(admin, s.m.Pause)))
	mux.Handle("POST "+prefix+"/vms/{id}/resume", wrap(s.vmAction(admin, s.m.Resume)))
	mux.Handle("POST "+prefix+"/vms/{id}/hibernate", wrap(s.vmAction(admin, s.m.Hibernate)))
	mux.Handle("POST "+prefix+"/vms/{id}/access", wrap(s.createAccess(admin)))
	mux.Handle("POST "+prefix+"/vms/{id}/ports/{port}/access", wrap(s.createPortAccess(admin)))
	mux.Handle("POST "+prefix+"/vms/{id}/snapshots", wrap(s.createSnapshot(admin)))
	mux.Handle("GET "+prefix+"/snapshots", wrap(s.listSnapshots(admin)))
	mux.Handle("GET "+prefix+"/snapshots/{id}", wrap(s.getSnapshot(admin)))
	mux.Handle("DELETE "+prefix+"/snapshots/{id}", wrap(s.deleteSnapshot(admin)))
}

// 所有者以外には404, 応答済み時はfalse
func (s *Server) lookupVM(w http.ResponseWriter, r *http.Request, admin, probe bool) (sandbox.VMStatus, bool) {
	st, err := s.m.Get(r.Context(), r.PathValue("id"), probe)
	if err == nil && !admin && st.Owner != principalOf(r).User {
		err = sandbox.ErrNotFound
	}
	if err != nil {
		s.writeError(w, err)
		return sandbox.VMStatus{}, false
	}
	if admin && r.Method != http.MethodGet {
		s.logAdmin(r, st.Owner)
	}
	return st, true
}

func (s *Server) lookupSnapshot(w http.ResponseWriter, r *http.Request, admin bool) (sandbox.Snapshot, bool) {
	snap, err := s.m.GetSnapshot(r.PathValue("id"))
	if err == nil && !admin && snap.Owner != principalOf(r).User {
		err = sandbox.ErrNotFound
	}
	if err != nil {
		s.writeError(w, err)
		return sandbox.Snapshot{}, false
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
}

// 本文なし時は既定値, 片方のみ指定時は残りに既定値
func (s *Server) decodeCreate(w http.ResponseWriter, r *http.Request) (sandbox.CreateOptions, bool) {
	var req createRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, errorBody("invalid request body: "+err.Error()))
		return sandbox.CreateOptions{}, false
	}
	o := sandbox.CreateOptions{IdleTimeout: req.IdleTimeout, Name: req.Name}
	if req.VCPUs != nil || req.MemoryMiB != nil {
		shape := s.m.DefaultShape()
		if req.VCPUs != nil {
			shape.VCPUs = *req.VCPUs
		}
		if req.MemoryMiB != nil {
			shape.MemoryMiB = *req.MemoryMiB
		}
		o.Shape = &shape
	}
	return o, true
}

func (s *Server) createVM(w http.ResponseWriter, r *http.Request) {
	o, ok := s.decodeCreate(w, r)
	if !ok {
		return
	}
	o.Owner = principalOf(r).User
	st, err := s.m.Create(r.Context(), o)
	if err != nil {
		s.writeError(w, err)
		return
	}
	s.respondVM(w, r, st, http.StatusCreated)
}

func (s *Server) restoreSnapshot(w http.ResponseWriter, r *http.Request) {
	o, ok := s.decodeCreate(w, r)
	if !ok {
		return
	}
	if _, ok := s.lookupSnapshot(w, r, false); !ok {
		return
	}
	o.Owner = principalOf(r).User
	st, err := s.m.Restore(r.Context(), r.PathValue("id"), o)
	if err != nil {
		s.writeError(w, err)
		return
	}
	s.respondVM(w, r, st, http.StatusCreated)
}

func (s *Server) respondVM(w http.ResponseWriter, r *http.Request, st sandbox.VMStatus, code int) {
	if r.URL.Query().Get("wait") == "ready" {
		timeout := defaultReadyTimeout
		if v := r.URL.Query().Get("timeout"); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, errorBody("invalid timeout: "+err.Error()))
				return
			}
			timeout = d
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		ready, err := s.m.WaitReady(ctx, st.ID)
		if err != nil {
			s.writeError(w, err)
			return
		}
		st = ready
	}
	writeJSON(w, code, st)
}

// admin時は?owner=の所有者のみ対象
func ownerFilter(r *http.Request, admin bool) func(string) bool {
	if !admin {
		user := principalOf(r).User
		return func(owner string) bool { return owner == user }
	}
	want, ok := r.URL.Query()["owner"]
	return func(owner string) bool { return !ok || owner == want[0] }
}

func (s *Server) listVMs(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		match := ownerFilter(r, admin)
		out := []sandbox.VMStatus{}
		for _, st := range s.m.List(r.Context()) {
			if match(st.Owner) {
				out = append(out, st)
			}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *Server) getVM(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if st, ok := s.lookupVM(w, r, admin, true); ok {
			writeJSON(w, http.StatusOK, st)
		}
	}
}

func (s *Server) deleteVM(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.lookupVM(w, r, admin, false); !ok {
			return
		}
		if err := s.m.Delete(r.Context(), r.PathValue("id")); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) startVM(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.lookupVM(w, r, admin, false); !ok {
			return
		}
		st, err := s.m.Start(r.Context(), r.PathValue("id"))
		if err != nil {
			s.writeError(w, err)
			return
		}
		s.respondVM(w, r, st, http.StatusOK)
	}
}

func (s *Server) vmAction(admin bool, fn func(context.Context, string) (sandbox.VMStatus, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.lookupVM(w, r, admin, false); !ok {
			return
		}
		st, err := fn(r.Context(), r.PathValue("id"))
		if err != nil {
			s.writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	}
}

// 所有者はVMの所有者
func (s *Server) createSnapshot(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.lookupVM(w, r, admin, false); !ok {
			return
		}
		snap, err := s.m.CreateSnapshot(r.Context(), r.PathValue("id"))
		if err != nil {
			s.writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, snap)
	}
}

func (s *Server) listSnapshots(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		match := ownerFilter(r, admin)
		out := []sandbox.Snapshot{}
		for _, snap := range s.m.ListSnapshots() {
			if match(snap.Owner) {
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
		if err := s.m.DeleteSnapshot(r.PathValue("id")); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) writeError(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, sandbox.ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, sandbox.ErrConflict):
		code = http.StatusConflict
	case errors.Is(err, sandbox.ErrInvalid):
		code = http.StatusBadRequest
	case errors.Is(err, sandbox.ErrNoCapacity):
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
		s.log.Info("http", "method", r.Method, "path", r.URL.Path, "status", rec.code, "elapsed", time.Since(start))
	})
}
