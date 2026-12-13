// gatewayからのトンネル経由の要求のみ処理
package nodeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/chan-mai/sandbox/orchestrator/internal/egress"
	"github.com/chan-mai/sandbox/orchestrator/internal/sandbox"
	"github.com/chan-mai/sandbox/orchestrator/internal/selfupdate"
)

const (
	defaultReadyTimeout = 120 * time.Second
	// CONNECTの接続方式指定, vsockまたはtcp
	DialHeader = "Sandbox-Dial"
)

type Server struct {
	m       *sandbox.Manager
	egress  *egress.Controller
	log     *slog.Logger
	version string
	updater *selfupdate.Updater
	// 応答送信後に呼出し
	restart func()
}

func New(m *sandbox.Manager, eg *egress.Controller, log *slog.Logger, version string) *Server {
	return &Server{m: m, egress: eg, log: log, version: version}
}

func (s *Server) EnableUpdate(u *selfupdate.Updater, restart func()) {
	s.updater, s.restart = u, restart
}

// gatewayと非互換の変更時に加算
const APIVersion = 1

type nodeInfo struct {
	Version    string           `json:"version"`
	APIVersion int              `json:"api_version"`
	SelfUpdate bool             `json:"self_update,omitempty"`
	Capacity   sandbox.Capacity `json:"capacity"`
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/node", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, nodeInfo{Version: s.version, APIVersion: APIVersion, SelfUpdate: s.updater != nil, Capacity: s.m.Capacity()})
	})
	mux.HandleFunc("GET /v1/images", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.m.ListImages())
	})
	mux.HandleFunc("GET /v1/vms", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.m.List(r.Context()))
	})
	mux.HandleFunc("POST /v1/vms", s.createVM)
	mux.HandleFunc("GET /v1/vms/{id}", func(w http.ResponseWriter, r *http.Request) {
		st, err := s.m.Get(r.Context(), r.PathValue("id"), r.URL.Query().Get("probe") != "false")
		s.respond(w, http.StatusOK, st, err)
	})
	mux.HandleFunc("PATCH /v1/vms/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name string `json:"name"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		st, err := s.m.Rename(r.Context(), r.PathValue("id"), req.Name)
		s.respond(w, http.StatusOK, st, err)
	})
	mux.HandleFunc("DELETE /v1/vms/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.m.Delete(r.Context(), r.PathValue("id")); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/vms/{id}/start", func(w http.ResponseWriter, r *http.Request) {
		st, err := s.m.Start(r.Context(), r.PathValue("id"))
		if err != nil {
			s.writeError(w, err)
			return
		}
		s.respondVM(w, r, st, http.StatusOK)
	})
	for action, fn := range map[string]func(context.Context, string) (sandbox.VMStatus, error){
		"stop": s.m.Stop, "pause": s.m.Pause, "resume": s.m.Resume, "hibernate": s.m.Hibernate,
	} {
		mux.HandleFunc("POST /v1/vms/{id}/"+action, func(w http.ResponseWriter, r *http.Request) {
			st, err := fn(r.Context(), r.PathValue("id"))
			s.respond(w, http.StatusOK, st, err)
		})
	}
	mux.HandleFunc("POST /v1/vms/{id}/snapshots", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		snap, err := s.m.CreateSnapshot(r.Context(), r.PathValue("id"), req.ID)
		s.respond(w, http.StatusCreated, snap, err)
	})
	mux.HandleFunc("GET /v1/snapshots", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.m.ListSnapshots())
	})
	mux.HandleFunc("GET /v1/snapshots/{id}", func(w http.ResponseWriter, r *http.Request) {
		snap, err := s.m.GetSnapshot(r.PathValue("id"))
		s.respond(w, http.StatusOK, snap, err)
	})
	mux.HandleFunc("DELETE /v1/snapshots/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.m.DeleteSnapshot(r.PathValue("id")); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/snapshots/{id}/restore", s.restoreSnapshot)
	mux.HandleFunc("PUT /v1/vms/{id}/egress", s.putEgress)
	mux.HandleFunc("PUT /v1/vms/{id}/env", s.putEnv)
	mux.HandleFunc("PATCH /v1/vms/{id}/env", s.putEnv)
	mux.HandleFunc("GET /v1/vms/{id}/egress/logs", s.egressLogs)
	mux.HandleFunc("POST /v1/egress/validate", s.validateEgress)
	mux.HandleFunc("GET /v1/egress/csr", s.egressCSR)
	mux.HandleFunc("PUT /v1/egress/ca", s.putEgressCA)
	mux.HandleFunc("POST /v1/owners/rename", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			From string `json:"from"`
			To   string `json:"to"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		if err := s.m.RenameOwner(req.From, req.To); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/update", s.update)
	mux.HandleFunc("POST /v1/owners/delete", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Owner string `json:"owner"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		if err := s.m.DeleteOwner(req.Owner); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			s.connect(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

type createRequest struct {
	VCPUs       *int              `json:"vcpus"`
	MemoryMiB   *int              `json:"memory_mib"`
	IdleTimeout *int              `json:"idle_timeout"`
	Name        string            `json:"name"`
	Owner       string            `json:"owner"`
	ID          string            `json:"id"`
	Egress      json.RawMessage   `json:"egress"`
	Env         map[string]string `json:"env"`
}

// 片方のみ指定時は残りに既定値
func (s *Server) decodeCreate(w http.ResponseWriter, r *http.Request) (sandbox.CreateOptions, bool) {
	var req createRequest
	if !decodeBody(w, r, &req) {
		return sandbox.CreateOptions{}, false
	}
	pol, err := parseEgress(req.Egress)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody(err.Error()))
		return sandbox.CreateOptions{}, false
	}
	o := sandbox.CreateOptions{IdleTimeout: req.IdleTimeout, Name: req.Name, Owner: req.Owner, ID: req.ID, Egress: pol, Env: req.Env}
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

// PUTは置換, PATCHはnullで削除
func (s *Server) putEnv(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Env map[string]*string `json:"env"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	st, err := s.m.SetEnv(r.Context(), r.PathValue("id"), req.Env, r.Method == http.MethodPut)
	s.respond(w, http.StatusOK, st, err)
}

// 空, nullで全通信拒否
func parseEgress(raw json.RawMessage) (*egress.Policy, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return nil, nil
	}
	return egress.ParsePolicy(t)
}

func (s *Server) putEgress(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody("invalid request body: "+err.Error()))
		return
	}
	pol, err := parseEgress(raw)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody(err.Error()))
		return
	}
	if err := s.m.SetEgress(r.PathValue("id"), pol); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// gatewayの保存済みポリシ用
func (s *Server) validateEgress(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody("invalid request body: "+err.Error()))
		return
	}
	if _, err := egress.ParsePolicy(bytes.TrimSpace(raw)); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody(err.Error()))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) egressLogs(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > egress.MaxLogLimit {
			writeJSON(w, http.StatusBadRequest, errorBody("limit must be 1-"+strconv.Itoa(egress.MaxLogLimit)))
			return
		}
		limit = n
	}
	logs, err := s.m.EgressLogs(r.PathValue("id"), limit)
	s.respond(w, http.StatusOK, logs, err)
}

func (s *Server) egressCSR(w http.ResponseWriter, r *http.Request) {
	if s.egress == nil {
		writeJSON(w, http.StatusNotFound, errorBody("egress control is disabled"))
		return
	}
	csr, err := s.egress.CSR()
	s.respond(w, http.StatusOK, map[string]string{"csr": string(csr)}, err)
}

func (s *Server) putEgressCA(w http.ResponseWriter, r *http.Request) {
	if s.egress == nil {
		writeJSON(w, http.StatusNotFound, errorBody("egress control is disabled"))
		return
	}
	var req struct {
		Cert string `json:"cert"`
		Root string `json:"root"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if err := s.egress.SetCA([]byte(req.Cert), []byte(req.Root)); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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

func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	id, portStr, err := net.SplitHostPort(r.Host)
	port, perr := strconv.Atoi(portStr)
	if err != nil || perr != nil || port < 1 || port > 65535 {
		writeJSON(w, http.StatusBadRequest, errorBody("CONNECT target must be <vm-id>:<port>"))
		return
	}
	transport := r.Header.Get(DialHeader)
	if transport != "vsock" && transport != "tcp" {
		writeJSON(w, http.StatusBadRequest, errorBody(DialHeader+" must be vsock or tcp"))
		return
	}
	release, err := s.m.TrackConnection(id)
	if err != nil {
		s.writeError(w, err)
		return
	}
	defer release()
	uds, err := s.m.EnsureRunning(r.Context(), id)
	if errors.Is(err, context.DeadlineExceeded) && r.Context().Err() == nil {
		w.Header().Set("Retry-After", "5")
		writeJSON(w, http.StatusServiceUnavailable, errorBody("vm is starting, retry later"))
		return
	}
	if err != nil {
		s.writeError(w, err)
		return
	}
	var up net.Conn
	if transport == "vsock" {
		up, err = sandbox.DialVsock(r.Context(), uds, uint32(port))
	} else {
		up, err = sandbox.DialGuestTCP(r.Context(), uds, port)
	}
	if err != nil {
		s.log.Warn("dial guest failed", "vm", id, "transport", transport, "port", port, "err", err)
		writeJSON(w, http.StatusBadGateway, errorBody("guest port "+portStr+" unavailable"))
		return
	}
	defer up.Close()
	relay(w, r, up)
}

// VM側終了時に要求bodyの読取りも終了
func relay(w http.ResponseWriter, r *http.Request, up net.Conn) {
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	if err := rc.Flush(); err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		io.Copy(up, r.Body)
		if cw, ok := up.(interface{ CloseWrite() error }); ok {
			cw.CloseWrite()
		}
	}()
	buf := make([]byte, 32<<10)
	for {
		n, err := up.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				break
			}
			if rc.Flush() != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	up.Close()
	r.Body.Close()
	<-done
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, errorBody("invalid request body: "+err.Error()))
		return false
	}
	return true
}

func (s *Server) respond(w http.ResponseWriter, code int, v any, err error) {
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, code, v)
}

func (s *Server) writeError(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, sandbox.ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, sandbox.ErrConflict):
		code = http.StatusConflict
	case errors.Is(err, sandbox.ErrInvalid), errors.Is(err, egress.ErrInvalid):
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
	json.NewEncoder(w).Encode(v)
}

// 置換後に応答, トンネル切断と再実行
func (s *Server) update(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version string `json:"version"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if s.updater == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "self update is disabled on this node"})
		return
	}
	s.log.Info("self update requested", "from", s.version, "to", req.Version)
	if err := s.updater.Update(r.Context(), req.Version); err != nil {
		code := http.StatusBadGateway
		switch {
		case errors.Is(err, selfupdate.ErrInvalid):
			code = http.StatusBadRequest
		case errors.Is(err, selfupdate.ErrBusy):
			code = http.StatusConflict
		}
		s.log.Error("self update failed", "to", req.Version, "err", err)
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	s.log.Info("executable replaced, restarting", "to", req.Version)
	w.WriteHeader(http.StatusAccepted)
	http.NewResponseController(w).Flush()
	// 応答のgatewayへの到達待ち
	time.AfterFunc(time.Second, s.restart)
}
