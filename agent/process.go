package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

const (
	// 標準出力, 標準エラー出力のフレーム先頭バイト
	processStdout   byte = 1
	processStderr   byte = 2
	maxProcessInput      = 32 << 20
	// SIGTERM後のSIGKILLまでの猶予
	processKillTimeout = 2 * time.Second
)

// テキスト: 制御JSON, バイナリ: 標準入出力
type processControl struct {
	Type     string `json:"type"`
	ExitCode *int   `json:"exit_code,omitempty"`
}

func parseEnv(values []string) (map[string]string, error) {
	env := make(map[string]string, len(values))
	for _, kv := range values {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, errBadRequest("env must be KEY=VALUE")
		}
		env[k] = v
	}
	return env, nil
}

func (s *server) process(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	argv := q["argv"]
	if len(argv) == 0 || argv[0] == "" {
		s.writeError(w, errBadRequest("argv is required"))
		return
	}
	env, err := parseEnv(q["env"])
	if err != nil {
		s.writeError(w, err)
		return
	}
	dir, err := s.workDir(q.Get("cwd"))
	if err != nil {
		s.writeError(w, err)
		return
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = s.env("dumb", env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		s.writeError(w, err)
		return
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		s.writeError(w, err)
		return
	}
	defer stdoutR.Close()
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		stdoutW.Close()
		s.writeError(w, err)
		return
	}
	defer stderrR.Close()
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	err = cmd.Start()
	stdoutW.Close()
	stderrW.Close()
	if err != nil {
		stdin.Close()
		s.writeError(w, err)
		return
	}
	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		close(exited)
	}()

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		killGroup(cmd, exited)
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(maxProcessInput)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var outputs sync.WaitGroup
	for _, o := range []struct {
		r      io.Reader
		stream byte
	}{{stdoutR, processStdout}, {stderrR, processStderr}} {
		outputs.Go(func() {
			buf := make([]byte, 32<<10)
			buf[0] = o.stream
			for {
				n, err := o.r.Read(buf[1:])
				if n > 0 && conn.Write(ctx, websocket.MessageBinary, buf[:n+1]) != nil {
					return
				}
				if err != nil {
					return
				}
			}
		})
	}
	outDone := make(chan struct{})
	go func() {
		outputs.Wait()
		close(outDone)
	}()
	clientGone := make(chan struct{})
	go func() {
		defer close(clientGone)
		defer stdin.Close()
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				// 入力閉鎖済みプロセスへの書込み失敗は無視
				stdin.Write(data)
				continue
			}
			var c processControl
			if json.Unmarshal(data, &c) == nil && c.Type == "close_stdin" {
				stdin.Close()
			}
		}
	}()

	select {
	case <-exited:
		// 子孫が出力パイプを保持する場合の待機上限
		select {
		case <-outDone:
		case <-time.After(ptyDrainTimeout):
		}
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		code := cmd.ProcessState.ExitCode()
		msg, _ := json.Marshal(processControl{Type: "exit", ExitCode: &code})
		wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
		conn.Write(wctx, websocket.MessageText, msg)
		wcancel()
		conn.Close(websocket.StatusNormalClosure, "")
	case <-clientGone:
		killGroup(cmd, exited)
	}
}

// SetpgidでPGID=PID
func killGroup(cmd *exec.Cmd, exited <-chan struct{}) {
	syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-exited:
	case <-time.After(processKillTimeout):
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	<-exited
}
