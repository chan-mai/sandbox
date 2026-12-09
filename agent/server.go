package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"syscall"
	"time"
)

type config struct {
	Shell      string
	Home       string
	Display    string
	JobsCgroup string
	Xdotool    string
	FFmpeg     string
	Xclip      string
	// 空でHOME配下
	RecordingsDir string
	Inhibitors    func(context.Context) ([]inhibitor, error)
	Systemctl     string
	DesktopUnits  []desktopUnit
	// 空でデスクトップへの再設定なし
	EnvApplied string
}

type server struct {
	cfg  config
	log  *slog.Logger
	desk desktop
	clip clipboard
	envs *envStore
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /exec", s.exec)
	mux.HandleFunc("GET /pty", s.pty)
	mux.HandleFunc("GET /process", s.process)
	mux.HandleFunc("GET /files", s.getFile)
	mux.HandleFunc("PUT /files", s.putFile)
	mux.HandleFunc("DELETE /files", s.deleteFile)
	mux.HandleFunc("GET /stat", s.stat)
	mux.HandleFunc("GET /activity", s.activity)
	mux.HandleFunc("GET /forward", s.forward)
	mux.HandleFunc("PUT /env", s.putEnv)
	mux.HandleFunc("PATCH /env", s.putEnv)
	mux.HandleFunc("GET /desktop/screenshot", s.screenshot)
	mux.HandleFunc("GET /desktop/screen", s.screen)
	mux.HandleFunc("POST /desktop/move", s.pointer(moveArgs))
	mux.HandleFunc("POST /desktop/click", s.pointer(clickArgs))
	mux.HandleFunc("POST /desktop/scroll", s.pointer(scrollArgs))
	mux.HandleFunc("POST /desktop/drag", s.drag)
	mux.HandleFunc("POST /desktop/type", s.typeText)
	mux.HandleFunc("POST /desktop/press", s.pressKey)
	mux.HandleFunc("POST /desktop/paste", s.paste)
	mux.HandleFunc("POST /desktop/recordings", s.startRecording)
	mux.HandleFunc("GET /desktop/recordings", s.listRecordings)
	mux.HandleFunc("GET /desktop/recordings/{id}", s.getRecording)
	mux.HandleFunc("POST /desktop/recordings/{id}/stop", s.stopRecording)
	mux.HandleFunc("DELETE /desktop/recordings/{id}", s.deleteRecording)
	return s.logRequests(mux)
}

// PATHは-lの/etc/profileで再設定, 優先順は実行単位, VM単位, 既定値
func (s *server) env(term string, extra map[string]string) []string {
	name := "root"
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	vars := map[string]string{
		"HOME":    s.cfg.Home,
		"USER":    name,
		"LOGNAME": name,
		"SHELL":   s.cfg.Shell,
		"TERM":    term,
		"LANG":    "C.UTF-8",
		"DISPLAY": s.cfg.Display,
		"PATH":    os.Getenv("PATH"),
	}
	maps.Copy(vars, s.envs.snapshot())
	maps.Copy(vars, extra)
	env := make([]string, 0, len(vars))
	for k, v := range vars {
		env = append(env, k+"="+v)
	}
	return env
}

func (s *server) workDir(dir string) (string, error) {
	if dir == "" {
		return s.cfg.Home, nil
	}
	if !filepath.IsAbs(dir) {
		return "", errBadRequest("cwd must be an absolute path")
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", errBadRequest("cwd is not a directory")
	}
	return filepath.Clean(dir), nil
}

type badRequest string

func (e badRequest) Error() string { return string(e) }

func errBadRequest(msg string) error { return badRequest(msg) }

func (s *server) writeError(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	var br badRequest
	switch {
	case errors.As(err, &br):
		code = http.StatusBadRequest
	case errors.Is(err, fs.ErrNotExist):
		code = http.StatusNotFound
	case errors.Is(err, fs.ErrPermission):
		code = http.StatusForbidden
	case errors.Is(err, fs.ErrExist), errors.Is(err, syscall.ENOTEMPTY),
		errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.EISDIR):
		code = http.StatusConflict
	}
	if code == http.StatusInternalServerError {
		s.log.Error("request failed", "err", err)
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.code = code
	r.ResponseWriter.WriteHeader(code)
}

// WebSocketのHijack用
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.log.Info("http", "method", r.Method, "path", r.URL.Path, "status", rec.code, "elapsed", time.Since(start))
	})
}
