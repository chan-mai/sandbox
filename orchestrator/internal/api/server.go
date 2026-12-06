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

	"github.com/chan-mai/sandbox/orchestrator/internal/sandbox"
)

const defaultReadyTimeout = 120 * time.Second

type Server struct {
	m    *sandbox.Manager
	auth *Auth
	log  *slog.Logger
	// 空でポートのプレビュー無効
	previewDomain string
}

func New(m *sandbox.Manager, auth *Auth, log *slog.Logger, previewDomain string) http.Handler {
	s := &Server{m: m, auth: auth, log: log, previewDomain: strings.ToLower(strings.Trim(previewDomain, "."))}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/vms", s.createVM)
	mux.HandleFunc("GET /v1/vms", s.listVMs)
	mux.HandleFunc("GET /v1/vms/{id}", s.getVM)
	mux.HandleFunc("DELETE /v1/vms/{id}", s.deleteVM)
	mux.HandleFunc("POST /v1/vms/{id}/start", s.startVM)
	mux.HandleFunc("POST /v1/vms/{id}/stop", s.vmAction(m.Stop))
	mux.HandleFunc("POST /v1/vms/{id}/pause", s.vmAction(m.Pause))
	mux.HandleFunc("POST /v1/vms/{id}/resume", s.vmAction(m.Resume))
	mux.HandleFunc("POST /v1/vms/{id}/hibernate", s.vmAction(m.Hibernate))
	mux.HandleFunc("POST /v1/vms/{id}/snapshots", s.createSnapshot)
	mux.HandleFunc("GET /v1/snapshots", s.listSnapshots)
	mux.HandleFunc("GET /v1/snapshots/{id}", s.getSnapshot)
	mux.HandleFunc("DELETE /v1/snapshots/{id}", s.deleteSnapshot)
	mux.HandleFunc("POST /v1/snapshots/{id}/restore", s.restoreSnapshot)
	mux.HandleFunc("POST /v1/vms/{id}/access", s.createAccess)
	mux.HandleFunc("POST /v1/vms/{id}/ports/{port}/access", s.createPortAccess)
	mux.HandleFunc("GET /v1/images", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, m.ListImages())
	})

	root := http.NewServeMux()
	root.Handle("/v1/", auth.requireAPI(mux))
	// 認証はVM, スコープ単位のアクセストークン
	root.HandleFunc("/vms/{id}/desktop/", s.proxyVM("desktop", ScopeDesktop, sandbox.DesktopPort))
	root.HandleFunc("/vms/{id}/cdp/", s.proxyVM("cdp", ScopeCDP, sandbox.CDPPort))
	root.HandleFunc("/vms/{id}/agent/", s.proxyVM("agent", ScopeAgent, sandbox.AgentPort))
	return s.logRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, port, ok := s.previewTarget(r.Host); ok {
			s.proxyPreview(w, r, id, port)
			return
		}
		root.ServeHTTP(w, r)
	}))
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

func (s *Server) listVMs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.m.List(r.Context()))
}

func (s *Server) getVM(w http.ResponseWriter, r *http.Request) {
	st, err := s.m.Get(r.Context(), r.PathValue("id"), true)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) deleteVM(w http.ResponseWriter, r *http.Request) {
	if err := s.m.Delete(r.Context(), r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) startVM(w http.ResponseWriter, r *http.Request) {
	st, err := s.m.Start(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	s.respondVM(w, r, st, http.StatusOK)
}

func (s *Server) vmAction(fn func(context.Context, string) (sandbox.VMStatus, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := fn(r.Context(), r.PathValue("id"))
		if err != nil {
			s.writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	}
}

func (s *Server) createSnapshot(w http.ResponseWriter, r *http.Request) {
	snap, err := s.m.CreateSnapshot(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, snap)
}

func (s *Server) listSnapshots(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.m.ListSnapshots())
}

func (s *Server) getSnapshot(w http.ResponseWriter, r *http.Request) {
	snap, err := s.m.GetSnapshot(r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) deleteSnapshot(w http.ResponseWriter, r *http.Request) {
	if err := s.m.DeleteSnapshot(r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
