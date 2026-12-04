package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const (
	maxExecRequest = 64 << 20
	maxOutput      = 8 << 20
	// 出力パイプ保持の子プロセス待機上限
	execWaitDelay = time.Second
)

type execRequest struct {
	Command string            `json:"command"`
	Cwd     string            `json:"cwd"`
	Env     map[string]string `json:"env"`
	Stdin   string            `json:"stdin"`
	Timeout string            `json:"timeout"`
}

type execResponse struct {
	ExitCode        int    `json:"exit_code"`
	Stdout          string `json:"stdout"`
	Stderr          string `json:"stderr"`
	StdoutTruncated bool   `json:"stdout_truncated,omitempty"`
	StderrTruncated bool   `json:"stderr_truncated,omitempty"`
	TimedOut        bool   `json:"timed_out,omitempty"`
}

type limitedBuffer struct {
	buf       []byte
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := min(len(p), maxOutput-len(b.buf))
	b.buf = append(b.buf, p[:n]...)
	if n < len(p) {
		b.truncated = true
	}
	return len(p), nil
}

func (s *server) exec(w http.ResponseWriter, r *http.Request) {
	var req execRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxExecRequest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		s.writeError(w, errBadRequest("invalid request body: "+err.Error()))
		return
	}
	if strings.TrimSpace(req.Command) == "" {
		s.writeError(w, errBadRequest("command is required"))
		return
	}
	dir, err := s.workDir(req.Cwd)
	if err != nil {
		s.writeError(w, err)
		return
	}
	ctx := r.Context()
	if req.Timeout != "" {
		d, err := time.ParseDuration(req.Timeout)
		if err != nil || d <= 0 {
			s.writeError(w, errBadRequest("timeout must be a positive duration"))
			return
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}

	var stdout, stderr limitedBuffer
	cmd := exec.CommandContext(ctx, s.cfg.Shell, "-lc", req.Command)
	cmd.Dir = dir
	cmd.Env = s.env("dumb", req.Env)
	cmd.Stdin = strings.NewReader(req.Stdin)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = execWaitDelay
	err = cmd.Run()
	if cmd.ProcessState == nil {
		s.writeError(w, err)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) && !errors.Is(err, exec.ErrWaitDelay) {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, execResponse{
		ExitCode:        cmd.ProcessState.ExitCode(),
		Stdout:          string(stdout.buf),
		Stderr:          string(stderr.buf),
		StdoutTruncated: stdout.truncated,
		StderrTruncated: stderr.truncated,
		TimedOut:        errors.Is(ctx.Err(), context.DeadlineExceeded),
	})
}
