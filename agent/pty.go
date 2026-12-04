package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/creack/pty"
)

const (
	defaultCols = 80
	defaultRows = 24
	// シェル終了後の残り出力送信待ち
	ptyDrainTimeout = 200 * time.Millisecond
	// SIGHUP後のSIGKILLまでの猶予
	ptyKillTimeout = 2 * time.Second
)

// テキスト: 制御JSON, バイナリ: 端末入出力
type ptyControl struct {
	Type     string `json:"type"`
	Cols     uint16 `json:"cols,omitempty"`
	Rows     uint16 `json:"rows,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
}

func parseSize(v string, def uint16) (uint16, error) {
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseUint(v, 10, 16)
	if err != nil || n == 0 {
		return 0, errBadRequest("cols and rows must be positive integers")
	}
	return uint16(n), nil
}

func (s *server) pty(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cols, err := parseSize(q.Get("cols"), defaultCols)
	if err != nil {
		s.writeError(w, err)
		return
	}
	rows, err := parseSize(q.Get("rows"), defaultRows)
	if err != nil {
		s.writeError(w, err)
		return
	}
	dir, err := s.workDir(q.Get("cwd"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()

	cmd := exec.Command(s.cfg.Shell, "-l")
	cmd.Dir = dir
	cmd.Env = s.env("xterm-256color", nil)
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		s.log.Error("start pty shell", "err", err)
		conn.Close(websocket.StatusInternalError, "failed to start shell")
		return
	}
	defer ptmx.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		buf := make([]byte, 32<<10)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				if conn.Write(ctx, websocket.MessageBinary, buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	clientGone := make(chan struct{})
	go func() {
		defer close(clientGone)
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				ptmx.Write(data)
				continue
			}
			var c ptyControl
			if json.Unmarshal(data, &c) == nil && c.Type == "resize" && c.Cols > 0 && c.Rows > 0 {
				pty.Setsize(ptmx, &pty.Winsize{Cols: c.Cols, Rows: c.Rows})
			}
		}
	}()
	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		close(exited)
	}()

	select {
	case <-exited:
		select {
		case <-outDone:
		case <-time.After(ptyDrainTimeout):
		}
		code := cmd.ProcessState.ExitCode()
		msg, _ := json.Marshal(ptyControl{Type: "exit", ExitCode: &code})
		wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
		conn.Write(wctx, websocket.MessageText, msg)
		wcancel()
		conn.Close(websocket.StatusNormalClosure, "")
	case <-clientGone:
		// pty.StartのSetsidでPGID=PID
		syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP)
		select {
		case <-exited:
		case <-time.After(ptyKillTimeout):
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-exited
		}
	}
}
