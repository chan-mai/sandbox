package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	maxInputRequest = 1 << 20
	inputTimeout    = 30 * time.Second
	maxScrollSteps  = 100
)

type desktop struct {
	// 並行操作時のキー, ボタン状態の混在防止
	mu  sync.Mutex
	rec recordings
}

// typeのマルチバイト文字変換にUTF-8ロケール必須
func (s *server) xEnv() []string {
	return []string{"DISPLAY=" + s.cfg.Display, "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
}

func (s *server) xdotool(ctx context.Context, stdin string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, inputTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.cfg.Xdotool, args...)
	cmd.Env = s.xEnv()
	cmd.Stdin = strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	s.desk.mu.Lock()
	defer s.desk.mu.Unlock()
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("xdotool %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func decodeInput(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxInputRequest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errBadRequest("invalid request body: " + err.Error())
	}
	return nil
}

func (s *server) screenshot(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), inputTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.cfg.FFmpeg, "-nostdin", "-loglevel", "error",
		"-f", "x11grab", "-i", s.cfg.Display, "-frames:v", "1", "-f", "image2pipe", "-c:v", "png", "-")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		s.writeError(w, fmt.Errorf("capture screen: %w: %s", err, strings.TrimSpace(stderr.String())))
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(stdout.Len()))
	w.Write(stdout.Bytes())
}

func (s *server) screen(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), inputTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.cfg.Xdotool, "getdisplaygeometry")
	cmd.Env = s.xEnv()
	out, err := cmd.Output()
	if err != nil {
		s.writeError(w, fmt.Errorf("xdotool getdisplaygeometry: %w", err))
		return
	}
	var width, height int
	if _, err := fmt.Sscan(string(out), &width, &height); err != nil {
		s.writeError(w, fmt.Errorf("parse display geometry %q: %w", out, err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"width": width, "height": height})
}

type pointerRequest struct {
	X      *int   `json:"x"`
	Y      *int   `json:"y"`
	Button string `json:"button"`
	Double bool   `json:"double"`
	DX     int    `json:"dx"`
	DY     int    `json:"dy"`
}

// 座標省略時は現在位置
func (p pointerRequest) moveArgs() ([]string, error) {
	if (p.X == nil) != (p.Y == nil) {
		return nil, errBadRequest("x and y must be specified together")
	}
	if p.X == nil {
		return nil, nil
	}
	if *p.X < 0 || *p.Y < 0 {
		return nil, errBadRequest("x and y must not be negative")
	}
	return []string{"mousemove", "--sync", strconv.Itoa(*p.X), strconv.Itoa(*p.Y)}, nil
}

var buttons = map[string]string{"": "1", "left": "1", "middle": "2", "right": "3"}

func clickArgs(p pointerRequest) ([]string, error) {
	args, err := p.moveArgs()
	if err != nil {
		return nil, err
	}
	b, ok := buttons[p.Button]
	if !ok {
		return nil, errBadRequest("button must be left, middle or right")
	}
	args = append(args, "click")
	if p.Double {
		args = append(args, "--repeat", "2")
	}
	return append(args, b), nil
}

// X11のボタン4-7がホイール上下左右
func scrollArgs(p pointerRequest) ([]string, error) {
	args, err := p.moveArgs()
	if err != nil {
		return nil, err
	}
	if p.DX == 0 && p.DY == 0 {
		return nil, errBadRequest("dx or dy is required")
	}
	for _, axis := range []struct {
		n        int
		neg, pos string
	}{{p.DY, "4", "5"}, {p.DX, "6", "7"}} {
		if axis.n == 0 {
			continue
		}
		b, n := axis.pos, axis.n
		if n < 0 {
			b, n = axis.neg, -n
		}
		if n > maxScrollSteps {
			return nil, errBadRequest("scroll steps must not exceed " + strconv.Itoa(maxScrollSteps))
		}
		args = append(args, "click", "--repeat", strconv.Itoa(n), b)
	}
	return args, nil
}

func (s *server) pointer(build func(pointerRequest) ([]string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req pointerRequest
		if err := decodeInput(w, r, &req); err != nil {
			s.writeError(w, err)
			return
		}
		args, err := build(req)
		if err == nil && len(args) == 0 {
			err = errBadRequest("x and y are required")
		}
		if err == nil {
			err = s.xdotool(r.Context(), "", args...)
		}
		if err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *server) typeText(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := decodeInput(w, r, &req); err != nil {
		s.writeError(w, err)
		return
	}
	if req.Text == "" {
		s.writeError(w, errBadRequest("text is required"))
		return
	}
	// 配列外の文字はxdotoolのキーコード再割当で欠落
	if strings.IndexFunc(req.Text, func(r rune) bool {
		return r > '~' || (r < ' ' && r != '\n' && r != '\t')
	}) >= 0 {
		s.writeError(w, errBadRequest("text must contain only printable ASCII characters, newline and tab"))
		return
	}
	// 引数経由は先頭の-をオプション扱い
	if err := s.xdotool(r.Context(), req.Text, "type", "--clearmodifiers", "--file", "-"); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) pressKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key string `json:"key"`
	}
	if err := decodeInput(w, r, &req); err != nil {
		s.writeError(w, err)
		return
	}
	key, err := xdotoolKey(req.Key)
	if err == nil {
		err = s.xdotool(r.Context(), "", "key", "--clearmodifiers", key)
	}
	if err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var keyAliases = map[string]string{
	"ctrl": "ctrl", "control": "ctrl",
	"alt": "alt", "option": "alt",
	"shift": "shift",
	"super": "super", "meta": "super", "cmd": "super", "command": "super", "win": "super",
	"enter": "Return", "return": "Return",
	"esc": "Escape", "escape": "Escape",
	"tab": "Tab", "space": "space",
	"backspace": "BackSpace", "delete": "Delete", "del": "Delete", "insert": "Insert",
	"up": "Up", "down": "Down", "left": "Left", "right": "Right",
	"arrowup": "Up", "arrowdown": "Down", "arrowleft": "Left", "arrowright": "Right",
	"home": "Home", "end": "End", "pageup": "Page_Up", "pagedown": "Page_Down",
	"+": "plus", "-": "minus", "=": "equal", "/": "slash", "\\": "backslash",
	".": "period", ",": "comma", ";": "semicolon", "'": "apostrophe", "`": "grave",
	"[": "bracketleft", "]": "bracketright",
}

func xdotoolKey(combo string) (string, error) {
	if strings.TrimSpace(combo) == "" {
		return "", errBadRequest("key is required")
	}
	var parts []string
	if strings.HasSuffix(combo, "++") {
		parts = append(strings.Split(strings.TrimSuffix(combo, "++"), "+"), "+")
	} else {
		parts = strings.Split(combo, "+")
	}
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if v, ok := keyAliases[strings.ToLower(p)]; ok {
			parts[i] = v
			continue
		}
		if len(p) == 1 && unicode.IsLetter(rune(p[0])) {
			parts[i] = strings.ToLower(p)
			continue
		}
		if p == "" || strings.IndexFunc(p, func(r rune) bool {
			return !(r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'))
		}) >= 0 {
			return "", errBadRequest(fmt.Sprintf("invalid key %q", p))
		}
		parts[i] = p
	}
	return strings.Join(parts, "+"), nil
}
