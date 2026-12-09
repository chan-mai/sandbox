package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/url"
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

	glideSpeed = 2.5 // px/ms
	glideMin   = 120 * time.Millisecond
	glideMax   = 600 * time.Millisecond
	glideFrame = 16 * time.Millisecond
	// アプリ側のイベント処理待ち
	dragHold = "0.05"

	scrollInterval = 50 * time.Millisecond
	scrollMax      = time.Second

	stableFramerate = 10
	// 300ms間無変化
	stableFrames         = 3
	defaultStableTimeout = 5 * time.Second
	defaultJPEGQuality   = 80

	// hoverで変化するUIの反応待ち
	hoverWait = "0.1"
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
	s.desk.mu.Lock()
	defer s.desk.mu.Unlock()
	_, err := s.runXdotool(ctx, stdin, args...)
	return err
}

// 呼出し側でdesk.mu保持
func (s *server) runXdotool(ctx context.Context, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, inputTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.cfg.Xdotool, args...)
	cmd.Env = s.xEnv()
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("xdotool %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func decodeInput(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxInputRequest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errBadRequest("invalid request body: " + err.Error())
	}
	return nil
}

type captureOptions struct {
	region        image.Rectangle
	width, height int
	format        string
	quality       int
	stable        bool
	timeout       time.Duration
}

func (s *server) screenshot(w http.ResponseWriter, r *http.Request) {
	opt, err := s.parseCapture(r.Context(), r.URL.Query())
	var data []byte
	if err == nil {
		data, err = s.capture(r.Context(), opt)
	}
	if err != nil {
		s.writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/"+opt.format)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}

func (s *server) parseCapture(ctx context.Context, q url.Values) (captureOptions, error) {
	opt := captureOptions{format: "png", timeout: inputTimeout}
	switch q.Get("wait") {
	case "":
		if q.Has("timeout") {
			return opt, errBadRequest("timeout requires wait=stable")
		}
	case "stable":
		opt.stable, opt.timeout = true, defaultStableTimeout
		if v := q.Get("timeout"); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 || d > inputTimeout {
				return opt, errBadRequest("timeout must be a positive duration up to " + inputTimeout.String())
			}
			opt.timeout = d
		}
	default:
		return opt, errBadRequest("wait must be stable")
	}

	switch q.Get("format") {
	case "", "png":
		if q.Has("quality") {
			return opt, errBadRequest("quality requires format=jpeg")
		}
	case "jpeg":
		opt.format, opt.quality = "jpeg", defaultJPEGQuality
		if v := q.Get("quality"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 100 {
				return opt, errBadRequest("quality must be an integer from 1 to 100")
			}
			opt.quality = n
		}
	default:
		return opt, errBadRequest("format must be png or jpeg")
	}

	var region []int
	if v := q.Get("region"); v != "" {
		for _, f := range strings.Split(v, ",") {
			n, err := strconv.Atoi(f)
			if err != nil {
				region = nil
				break
			}
			region = append(region, n)
		}
		if len(region) != 4 {
			return opt, errBadRequest("region must be x,y,width,height")
		}
	}
	width := 0
	if v := q.Get("width"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return opt, errBadRequest("width must be a positive integer")
		}
		width = n
	}

	sw, sh, err := s.displayGeometry(ctx)
	if err != nil {
		return opt, err
	}
	opt.region = image.Rect(0, 0, sw, sh)
	if region != nil {
		opt.region = image.Rect(region[0], region[1], region[0]+region[2], region[1]+region[3])
		if region[2] < 1 || region[3] < 1 || !opt.region.In(image.Rect(0, 0, sw, sh)) {
			return opt, errBadRequest(fmt.Sprintf("region must be within the %dx%d screen", sw, sh))
		}
	}
	opt.width, opt.height = opt.region.Dx(), opt.region.Dy()
	if width != 0 {
		if width > opt.width {
			return opt, errBadRequest("width must not exceed the captured width " + strconv.Itoa(opt.width))
		}
		opt.height = max(1, int(math.Round(float64(opt.height)*float64(width)/float64(opt.width))))
		opt.width = width
	}
	return opt, nil
}

// stable時はstableFrames連続無変化時のフレーム, timeout時は最新フレーム
func (s *server) capture(ctx context.Context, opt captureOptions) ([]byte, error) {
	capCtx, cancel := context.WithTimeout(ctx, opt.timeout)
	defer cancel()
	// 既定probesize(5MB)分のフレーム待ち回避
	args := []string{"-nostdin", "-loglevel", "error", "-probesize", "32", "-f", "x11grab"}
	if opt.stable {
		args = append(args, "-framerate", strconv.Itoa(stableFramerate))
	}
	args = append(args, "-video_size", fmt.Sprintf("%dx%d", opt.region.Dx(), opt.region.Dy()),
		"-grab_x", strconv.Itoa(opt.region.Min.X), "-grab_y", strconv.Itoa(opt.region.Min.Y), "-i", s.cfg.Display)
	if opt.width != opt.region.Dx() || opt.height != opt.region.Dy() {
		args = append(args, "-vf", fmt.Sprintf("scale=%d:%d:flags=area", opt.width, opt.height))
	}
	if !opt.stable {
		args = append(args, "-frames:v", "1")
	}
	cmd := exec.CommandContext(capCtx, s.cfg.FFmpeg, append(args, "-f", "rawvideo", "-pix_fmt", "rgba", "-")...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("capture screen: %w", err)
	}
	defer cmd.Wait()
	defer cancel()

	size := opt.width * opt.height * 4
	cur, next := make([]byte, size), make([]byte, size)
	frames, same := 0, 0
	for {
		if _, err := io.ReadFull(stdout, next); err != nil {
			// 親ctx終了時は中断, capCtxのみ終了時はtimeout到達
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if opt.stable && frames > 0 && capCtx.Err() != nil {
				break
			}
			cancel()
			cmd.Wait()
			return nil, fmt.Errorf("capture screen: %w: %s", err, strings.TrimSpace(stderr.String()))
		}
		if frames > 0 && bytes.Equal(cur, next) {
			same++
		} else {
			same = 0
		}
		cur, next = next, cur
		frames++
		if !opt.stable || same >= stableFrames {
			break
		}
	}

	var buf bytes.Buffer
	img := &image.RGBA{Pix: cur, Stride: opt.width * 4, Rect: image.Rect(0, 0, opt.width, opt.height)}
	if opt.format == "jpeg" {
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: opt.quality})
	} else {
		err = png.Encode(&buf, img)
	}
	if err != nil {
		return nil, fmt.Errorf("encode screenshot: %w", err)
	}
	return buf.Bytes(), nil
}

func (s *server) displayGeometry(ctx context.Context) (int, int, error) {
	ctx, cancel := context.WithTimeout(ctx, inputTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.cfg.Xdotool, "getdisplaygeometry")
	cmd.Env = s.xEnv()
	out, err := cmd.Output()
	if err != nil {
		return 0, 0, fmt.Errorf("xdotool getdisplaygeometry: %w", err)
	}
	var width, height int
	if _, err := fmt.Sscan(string(out), &width, &height); err != nil {
		return 0, 0, fmt.Errorf("parse display geometry %q: %w", out, err)
	}
	return width, height, nil
}

func (s *server) screen(w http.ResponseWriter, r *http.Request) {
	width, height, err := s.displayGeometry(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"width": width, "height": height})
}

type position struct {
	X *int `json:"x"`
	Y *int `json:"y"`
}

type pointerRequest struct {
	position
	Button string `json:"button"`
	Double bool   `json:"double"`
	DX     int    `json:"dx"`
	DY     int    `json:"dy"`
}

type point struct{ X, Y int }

func (p position) target() (*point, error) {
	if (p.X == nil) != (p.Y == nil) {
		return nil, errBadRequest("x and y must be specified together")
	}
	if p.X == nil {
		return nil, nil
	}
	if *p.X < 0 || *p.Y < 0 {
		return nil, errBadRequest("x and y must not be negative")
	}
	return &point{*p.X, *p.Y}, nil
}

func glideArgs(from, to point) []string {
	var args []string
	dx, dy := float64(to.X-from.X), float64(to.Y-from.Y)
	if dist := math.Hypot(dx, dy); dist >= 2 {
		d := min(max(time.Duration(dist/glideSpeed*float64(time.Millisecond)), glideMin), glideMax)
		n := int(d / glideFrame)
		sleep := strconv.FormatFloat(glideFrame.Seconds(), 'f', -1, 64)
		for i := 1; i < n; i++ {
			t := float64(i) / float64(n)
			e := t * t * (3 - 2*t)
			args = append(args, "mousemove",
				strconv.Itoa(from.X+int(math.Round(dx*e))), strconv.Itoa(from.Y+int(math.Round(dy*e))),
				"sleep", sleep)
		}
	}
	return append(args, "mousemove", "--sync", strconv.Itoa(to.X), strconv.Itoa(to.Y))
}

var buttons = map[string]string{"": "1", "left": "1", "middle": "2", "right": "3"}

func moveArgs(pointerRequest) ([]string, error) { return nil, nil }

func buttonArg(name string) (string, error) {
	b, ok := buttons[name]
	if !ok {
		return "", errBadRequest("button must be left, middle or right")
	}
	return b, nil
}

func clickArgs(p pointerRequest) ([]string, error) {
	b, err := buttonArg(p.Button)
	if err != nil {
		return nil, err
	}
	var args []string
	if p.X != nil {
		args = append(args, "sleep", hoverWait)
	}
	args = append(args, "click")
	if p.Double {
		args = append(args, "--repeat", "2")
	}
	return append(args, b), nil
}

// X11のボタン4-7がホイール上下左右
func scrollArgs(p pointerRequest) ([]string, error) {
	if p.DX == 0 && p.DY == 0 {
		return nil, errBadRequest("dx or dy is required")
	}
	var args []string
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
		args = append(args, scrollTicks(b, n)...)
	}
	return args, nil
}

// 入力時刻はsmoothstep逆関数, --delayはクリック後待機
func scrollTicks(button string, n int) []string {
	if n == 1 {
		return []string{"click", button}
	}
	total := min(time.Duration(n-1)*scrollInterval, scrollMax)
	at := func(k int) time.Duration {
		y := float64(k) / float64(n-1)
		return time.Duration(float64(total) * (0.5 - math.Sin(math.Asin(1-2*y)/3))).Round(time.Millisecond)
	}
	var args []string
	for k := 1; k < n; k++ {
		args = append(args, "click", "--delay", strconv.FormatInt((at(k)-at(k-1)).Milliseconds(), 10), button)
	}
	return append(args, "click", button)
}

func (s *server) pointer(build func(pointerRequest) ([]string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req pointerRequest
		if err := decodeInput(w, r, &req); err != nil {
			s.writeError(w, err)
			return
		}
		to, err := req.target()
		var args []string
		if err == nil {
			args, err = build(req)
		}
		if err == nil && to == nil && len(args) == 0 {
			err = errBadRequest("x and y are required")
		}
		if err == nil {
			err = s.pointerInput(r.Context(), to, args)
		}
		if err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *server) pointerInput(ctx context.Context, to *point, action []string) error {
	s.desk.mu.Lock()
	defer s.desk.mu.Unlock()
	var args []string
	if to != nil {
		from, err := s.mouseLocation(ctx)
		if err != nil {
			return err
		}
		args = glideArgs(from, *to)
	}
	_, err := s.runXdotool(ctx, "", append(args, action...)...)
	return err
}

// 呼出し側でdesk.mu保持
func (s *server) mouseLocation(ctx context.Context) (point, error) {
	out, err := s.runXdotool(ctx, "", "getmouselocation")
	if err != nil {
		return point{}, err
	}
	var p point
	if _, err := fmt.Sscanf(out, "x:%d y:%d", &p.X, &p.Y); err != nil {
		return point{}, fmt.Errorf("parse mouse location %q: %w", strings.TrimSpace(out), err)
	}
	return p, nil
}

type dragRequest struct {
	From   *position `json:"from"`
	To     *position `json:"to"`
	Button string    `json:"button"`
}

func (s *server) drag(w http.ResponseWriter, r *http.Request) {
	var req dragRequest
	if err := decodeInput(w, r, &req); err != nil {
		s.writeError(w, err)
		return
	}
	var from, to *point
	var err error
	if req.From != nil {
		from, err = req.From.target()
		if err == nil && from == nil {
			err = errBadRequest("from requires x and y")
		}
	}
	if err == nil && req.To != nil {
		to, err = req.To.target()
	}
	if err == nil && to == nil {
		err = errBadRequest("to requires x and y")
	}
	var b string
	if err == nil {
		b, err = buttonArg(req.Button)
	}
	if err == nil {
		err = s.dragInput(r.Context(), from, *to, b)
	}
	if err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) dragInput(ctx context.Context, from *point, to point, button string) error {
	s.desk.mu.Lock()
	defer s.desk.mu.Unlock()
	start, err := s.mouseLocation(ctx)
	if err != nil {
		return err
	}
	var args []string
	if from != nil {
		args = glideArgs(start, *from)
		start = *from
	}
	args = append(args, "mousedown", button, "sleep", dragHold)
	args = append(args, glideArgs(start, to)...)
	args = append(args, "sleep", dragHold, "mouseup", button)
	if _, err := s.runXdotool(ctx, "", args...); err != nil {
		// 途中失敗時の押下状態残留防止
		s.runXdotool(context.WithoutCancel(ctx), "", "mouseup", button)
		return err
	}
	return nil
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
