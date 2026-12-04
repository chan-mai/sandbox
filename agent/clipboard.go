package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	clipboardReadyTimeout = 2 * time.Second
	clipboardPollInterval = 20 * time.Millisecond
)

type clipboard struct {
	mu sync.Mutex
	// CLIPBOARD選択の所有中プロセス
	owner *exec.Cmd
}

func (s *server) paste(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
		Key  string `json:"key"`
	}
	if err := decodeInput(w, r, &req); err != nil {
		s.writeError(w, err)
		return
	}
	if req.Text == "" {
		s.writeError(w, errBadRequest("text is required"))
		return
	}
	if req.Key == "" {
		req.Key = "Ctrl+V"
	}
	key, err := xdotoolKey(req.Key)
	if err == nil {
		err = s.setClipboard(r.Context(), req.Text)
	}
	if err == nil {
		err = s.xdotool(r.Context(), "", "key", "--clearmodifiers", key)
	}
	if err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// -quietで前面実行, 所有権取得は読出しで確認
func (s *server) setClipboard(ctx context.Context, text string) error {
	s.clip.mu.Lock()
	defer s.clip.mu.Unlock()
	if s.clip.owner != nil {
		s.clip.owner.Process.Kill()
		s.clip.owner = nil
	}
	cmd := exec.Command(s.cfg.Xclip, "-quiet", "-selection", "clipboard", "-i")
	cmd.Env = s.xEnv()
	cmd.Stdin = strings.NewReader(text)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start xclip: %w", err)
	}
	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		close(exited)
	}()
	s.clip.owner = cmd

	ctx, cancel := context.WithTimeout(ctx, clipboardReadyTimeout)
	defer cancel()
	for {
		out := exec.CommandContext(ctx, s.cfg.Xclip, "-o", "-selection", "clipboard", "-target", "UTF8_STRING")
		out.Env = s.xEnv()
		if got, err := out.Output(); err == nil && bytes.Equal(got, []byte(text)) {
			return nil
		}
		select {
		case <-exited:
			s.clip.owner = nil
			return errors.New("xclip exited before owning the clipboard")
		case <-ctx.Done():
			return fmt.Errorf("clipboard not ready: %w", ctx.Err())
		case <-time.After(clipboardPollInterval):
		}
	}
}
