package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 引数をlogへ追記
func fakeCommand(t *testing.T, script string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	path := filepath.Join(dir, "cmd")
	body := "#!/bin/sh\necho \"$*\" >> " + log + "\n" + script + "\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, log
}

func readLog(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestXdotoolKey(t *testing.T) {
	for in, want := range map[string]string{
		"Ctrl+L":           "ctrl+l",
		"ctrl+shift+Tab":   "ctrl+shift+Tab",
		"Enter":            "Return",
		"Cmd+Alt+Esc":      "super+alt+Escape",
		"Ctrl++":           "ctrl+plus",
		"Ctrl+/":           "ctrl+slash",
		"F5":               "F5",
		"PageDown":         "Page_Down",
		"XF86AudioMute":    "XF86AudioMute",
		" Ctrl + Shift+A ": "ctrl+shift+a",
	} {
		got, err := xdotoolKey(in)
		if err != nil || got != want {
			t.Errorf("xdotoolKey(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "Ctrl+", "--help", "Ctrl+$(id)", "a b"} {
		if got, err := xdotoolKey(in); err == nil {
			t.Errorf("xdotoolKey(%q) = %q, want error", in, got)
		}
	}
}

func TestDesktopInput(t *testing.T) {
	stdinLog := filepath.Join(t.TempDir(), "stdin")
	xdo, log := fakeCommand(t, `if [ "$1" = type ]; then IFS= read -r l; printf '%s\n' "$l" >> `+stdinLog+`; fi
if [ "$1" = getmouselocation ]; then echo "x:100 y:50 screen:0 window:1"; fi`)
	ts, _ := newTestServerWith(t, func(c *config) { c.Xdotool = xdo })

	cases := []struct {
		path, body string
		code       int
	}{
		{"/desktop/click", `{"x":10,"y":20}`, 204},
		{"/desktop/click", `{"button":"right","double":true}`, 204},
		{"/desktop/move", `{"x":1,"y":2}`, 204},
		{"/desktop/scroll", `{"dy":-3,"dx":2}`, 204},
		{"/desktop/type", `{"text":"-n hello\n"}`, 204},
		{"/desktop/type", `{"text":"\t~ !"}`, 204},
		{"/desktop/press", `{"key":"Ctrl+L"}`, 204},
		{"/desktop/drag", `{"to":{"x":300,"y":200}}`, 204},
		{"/desktop/drag", `{"from":{"x":10,"y":20},"to":{"x":30,"y":40},"button":"right"}`, 204},
		{"/desktop/click", `{"x":10}`, 400},
		{"/desktop/click", `{"x":-1,"y":0}`, 400},
		{"/desktop/click", `{"button":"back"}`, 400},
		{"/desktop/move", `{}`, 400},
		{"/desktop/scroll", `{"dy":101}`, 400},
		{"/desktop/scroll", `{}`, 400},
		{"/desktop/type", `{"text":""}`, 400},
		{"/desktop/type", `{"text":"日本語"}`, 400},
		{"/desktop/type", `{"text":"caf\u00e9"}`, 400},
		{"/desktop/type", `{"text":"a\u001bb"}`, 400},
		{"/desktop/press", `{"key":"--version"}`, 400},
		{"/desktop/press", `{"key":"L","extra":1}`, 400},
		{"/desktop/drag", `{}`, 400},
		{"/desktop/drag", `{"from":{"x":1,"y":1}}`, 400},
		{"/desktop/drag", `{"to":{"x":1}}`, 400},
		{"/desktop/drag", `{"from":{},"to":{"x":1,"y":1}}`, 400},
		{"/desktop/drag", `{"to":{"x":-1,"y":1}}`, 400},
		{"/desktop/drag", `{"to":{"x":1,"y":1},"button":"back"}`, 400},
		{"/desktop/drag", `{"x":1,"y":1}`, 400},
	}
	for _, c := range cases {
		if code, body, _ := do(t, http.MethodPost, ts.URL+c.path, strings.NewReader(c.body)); code != c.code {
			t.Errorf("%s %s: status %d, want %d: %s", c.path, c.body, code, c.code, body)
		}
	}
	glide := func(x, y int, action ...string) string {
		return strings.Join(append(glideArgs(point{100, 50}, point{x, y}), action...), " ")
	}
	want := []string{
		"getmouselocation",
		glide(10, 20, "sleep", hoverWait, "click", "1"),
		"click --repeat 2 3",
		"getmouselocation",
		glide(1, 2),
		"click --delay 50 4 click --delay 50 4 click 4 click --delay 50 7 click 7",
		"type --clearmodifiers --file -",
		"type --clearmodifiers --file -",
		"key --clearmodifiers ctrl+l",
		"getmouselocation",
		strings.Join(slices.Concat([]string{"mousedown", "1", "sleep", dragHold},
			glideArgs(point{100, 50}, point{300, 200}), []string{"sleep", dragHold, "mouseup", "1"}), " "),
		"getmouselocation",
		strings.Join(slices.Concat(glideArgs(point{100, 50}, point{10, 20}), []string{"mousedown", "3", "sleep", dragHold},
			glideArgs(point{10, 20}, point{30, 40}), []string{"sleep", dragHold, "mouseup", "3"}), " "),
	}
	if got := readLog(t, log); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("xdotool calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if data, _ := os.ReadFile(stdinLog); string(data) != "-n hello\n\t~ !\n" {
		t.Errorf("type stdin = %q", data)
	}
}

func TestGlideArgs(t *testing.T) {
	if got := strings.Join(glideArgs(point{5, 5}, point{6, 6}), " "); got != "mousemove --sync 6 6" {
		t.Errorf("short distance: %q", got)
	}
	for _, c := range []struct {
		from, to point
		moves    int
	}{
		{point{0, 0}, point{100, 0}, 7},
		{point{1000, 800}, point{0, 0}, 32},
	} {
		args := glideArgs(c.from, c.to)
		var xs, ys []int
		for i := 0; i < len(args); i++ {
			if args[i] != "mousemove" {
				continue
			}
			if args[i+1] == "--sync" {
				i++
			}
			x, _ := strconv.Atoi(args[i+1])
			y, _ := strconv.Atoi(args[i+2])
			xs, ys = append(xs, x), append(ys, y)
		}
		last := len(xs) - 1
		if len(xs) != c.moves || xs[last] != c.to.X || ys[last] != c.to.Y ||
			strings.Join(args[len(args)-4:], " ") != fmt.Sprintf("mousemove --sync %d %d", c.to.X, c.to.Y) {
			t.Errorf("%v -> %v: %q", c.from, c.to, args)
			continue
		}
		for i := 1; i <= last; i++ {
			if (xs[i]-xs[i-1])*(c.to.X-c.from.X) < 0 || (ys[i]-ys[i-1])*(c.to.Y-c.from.Y) < 0 {
				t.Errorf("%v -> %v: not monotonic at %d: %v %v", c.from, c.to, i, xs, ys)
			}
		}
		if abs(xs[last/2]-xs[last/2-1]) <= abs(xs[0]-c.from.X) {
			t.Errorf("%v -> %v: no acceleration: %v", c.from, c.to, xs)
		}
	}
}

func abs(n int) int { return max(n, -n) }

func TestScrollTicks(t *testing.T) {
	if got := strings.Join(scrollTicks("5", 1), " "); got != "click 5" {
		t.Errorf("single tick: %q", got)
	}
	args := scrollTicks("5", maxScrollSteps)
	var sleeps []int
	clicks := 0
	for i, a := range args {
		switch a {
		case "click":
			clicks++
		case "--delay":
			v, _ := strconv.Atoi(args[i+1])
			sleeps = append(sleeps, v)
		}
	}
	total := 0
	for _, v := range sleeps {
		total += v
	}
	last := len(sleeps) - 1
	if clicks != maxScrollSteps || int64(total) != scrollMax.Milliseconds() ||
		sleeps[0] != sleeps[last] || sleeps[last/2] >= sleeps[0] {
		t.Errorf("clicks %d, total %dms, delays %v", clicks, total, sleeps)
	}
}

func TestDragReleasesButtonOnFailure(t *testing.T) {
	xdo, log := fakeCommand(t, `case "$1" in getmouselocation) echo "x:0 y:0 screen:0 window:1";; mousedown) exit 1;; esac`)
	ts, _ := newTestServerWith(t, func(c *config) { c.Xdotool = xdo })
	if code, body, _ := do(t, http.MethodPost, ts.URL+"/desktop/drag", strings.NewReader(`{"to":{"x":50,"y":50}}`)); code != 500 {
		t.Errorf("drag: %d %s", code, body)
	}
	if got := readLog(t, log); len(got) != 3 || got[2] != "mouseup 1" {
		t.Errorf("xdotool calls: %q", got)
	}
}

func TestDesktopScreen(t *testing.T) {
	xdo, _ := fakeCommand(t, `echo "1280 720"`)
	ts, _ := newTestServerWith(t, func(c *config) { c.Xdotool = xdo })
	code, body, _ := do(t, http.MethodGet, ts.URL+"/desktop/screen", nil)
	if code != 200 || strings.TrimSpace(string(body)) != `{"height":720,"width":1280}` {
		t.Errorf("screen: %d %s", code, body)
	}
}

// 2x1画面, 1ピクセル目の赤成分が値の生フレームを0.1秒間隔で出力
func fakeFrames(values string) string {
	return `for v in ` + values + `; do printf "\\$(printf %o $v)\\0\\0\\377\\0\\0\\0\\377"; sleep 0.1; done; exec sleep 60`
}

func TestScreenshotWaitStable(t *testing.T) {
	xdo, _ := fakeCommand(t, `echo "2 1"`)
	for _, c := range []struct {
		name, frames, query string
		red                 uint8
		min, max            time.Duration
	}{
		{"settles", fakeFrames("1 2 3 4 4 4 4 4 4 4"), "?wait=stable", 4, 600 * time.Millisecond, 2 * time.Second},
		{"timeout", fakeFrames("1 2 1 2 1 2 1 2 1 2 1 2 1 2 1 2 1 2 1 2"), "?wait=stable&timeout=500ms", 0, 400 * time.Millisecond, 1500 * time.Millisecond},
	} {
		t.Run(c.name, func(t *testing.T) {
			ff, log := fakeCommand(t, c.frames)
			ts, _ := newTestServerWith(t, func(cfg *config) {
				cfg.FFmpeg = ff
				cfg.Xdotool = xdo
			})
			start := time.Now()
			code, body, _ := do(t, http.MethodGet, ts.URL+"/desktop/screenshot"+c.query, nil)
			el := time.Since(start)
			if code != 200 {
				t.Fatalf("status %d: %s", code, body)
			}
			img, err := png.Decode(bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			r, _, _, a := img.At(0, 0).RGBA()
			if img.Bounds().Dx() != 2 || img.Bounds().Dy() != 1 || a != 0xffff || (c.red != 0 && uint8(r>>8) != c.red) {
				t.Errorf("image %v, pixel r=%d a=%d", img.Bounds(), r>>8, a)
			}
			if el < c.min || el > c.max {
				t.Errorf("elapsed %v, want %v-%v", el, c.min, c.max)
			}
			if got := readLog(t, log); !strings.Contains(got[0], "-framerate 10 -video_size 2x1 -grab_x 0 -grab_y 0 -i :0 -f rawvideo -pix_fmt rgba -") {
				t.Errorf("ffmpeg args: %q", got)
			}
		})
	}
}

func TestScreenshotOptions(t *testing.T) {
	xdo, _ := fakeCommand(t, `echo "100 50"`)
	for _, c := range []struct {
		query, args, contentType string
		width, height            int
	}{
		{"", "-video_size 100x50 -grab_x 0 -grab_y 0 -i :0 -frames:v 1 -f rawvideo", "image/png", 100, 50},
		{"?format=jpeg&quality=50&width=40", "-video_size 100x50 -grab_x 0 -grab_y 0 -i :0 -vf scale=40:20:flags=area -frames:v 1 -f rawvideo", "image/jpeg", 40, 20},
		{"?region=10,20,40,30&width=20&format=png", "-video_size 40x30 -grab_x 10 -grab_y 20 -i :0 -vf scale=20:15:flags=area -frames:v 1 -f rawvideo", "image/png", 20, 15},
		{"?region=60,0,40,50&wait=stable", "-framerate 10 -video_size 40x50 -grab_x 60 -grab_y 0 -i :0 -f rawvideo", "image/png", 40, 50},
	} {
		ff, log := fakeCommand(t, fmt.Sprintf(`while :; do head -c %d /dev/zero; sleep 0.05; done`, c.width*c.height*4))
		ts, _ := newTestServerWith(t, func(cfg *config) {
			cfg.FFmpeg = ff
			cfg.Xdotool = xdo
		})
		code, body, h := do(t, http.MethodGet, ts.URL+"/desktop/screenshot"+c.query, nil)
		if code != 200 {
			t.Errorf("%s: status %d: %s", c.query, code, body)
			continue
		}
		var img image.Image
		var err error
		if c.contentType == "image/jpeg" {
			img, err = jpeg.Decode(bytes.NewReader(body))
		} else {
			img, err = png.Decode(bytes.NewReader(body))
		}
		if err != nil || h.Get("Content-Type") != c.contentType || img.Bounds() != image.Rect(0, 0, c.width, c.height) {
			t.Errorf("%s: %s, err %v", c.query, h.Get("Content-Type"), err)
		}
		if got := readLog(t, log); !strings.Contains(got[0], c.args) {
			t.Errorf("%s: ffmpeg args %q, want %q", c.query, got[0], c.args)
		}
	}
}

func TestScreenshotQuery(t *testing.T) {
	xdo, _ := fakeCommand(t, `echo "100 50"`)
	ts, _ := newTestServerWith(t, func(c *config) { c.Xdotool = xdo })
	for _, q := range []string{
		"?wait=idle", "?timeout=1s", "?wait=stable&timeout=0s", "?wait=stable&timeout=31s", "?wait=stable&timeout=x",
		"?format=gif", "?quality=80", "?format=png&quality=80", "?format=jpeg&quality=0", "?format=jpeg&quality=101",
		"?width=0", "?width=101", "?region=0,0,50,50&width=51",
		"?region=1,2,3", "?region=1,2,3,x", "?region=0,0,0,10", "?region=-1,0,10,10", "?region=90,0,11,10", "?region=0,40,10,11",
	} {
		if code, body, _ := do(t, http.MethodGet, ts.URL+"/desktop/screenshot"+q, nil); code != 400 {
			t.Errorf("%s: %d %s", q, code, body)
		}
	}
}

func TestRecordingLifecycle(t *testing.T) {
	// 最後の引数が出力先, 標準入力のqで終了
	ff, _ := fakeCommand(t, `for a; do out=$a; done; echo start > "$out"; read -r q; echo "stop $q" >> "$out"`)
	ts, home := newTestServerWith(t, func(c *config) { c.FFmpeg = ff })

	code, body, _ := do(t, http.MethodPost, ts.URL+"/desktop/recordings", strings.NewReader(`{"framerate":5}`))
	if code != 201 {
		t.Fatalf("start: %d %s", code, body)
	}
	var rec recordingInfo
	json.Unmarshal(body, &rec)
	if !validRecordingID(rec.ID) || rec.State != "recording" || rec.StartedAt == nil ||
		rec.Path != filepath.Join(home, ".local/share/sandbox-agent/recordings", rec.ID+".mp4") {
		t.Fatalf("start: %+v", rec)
	}

	code, body, _ = do(t, http.MethodGet, ts.URL+"/desktop/recordings", nil)
	if code != 200 || !strings.Contains(string(body), `"state":"recording"`) {
		t.Errorf("list: %d %s", code, body)
	}

	code, body, _ = do(t, http.MethodPost, ts.URL+"/desktop/recordings/"+rec.ID+"/stop", nil)
	rec = recordingInfo{}
	json.Unmarshal(body, &rec)
	if code != 200 || rec.State != "stopped" || rec.StartedAt != nil {
		t.Fatalf("stop: %d %s", code, body)
	}
	if data, _ := os.ReadFile(rec.Path); string(data) != "start\nstop q\n" || rec.Size != int64(len(data)) {
		t.Errorf("recording file = %q, size %d", data, rec.Size)
	}

	code, body, _ = do(t, http.MethodGet, ts.URL+"/files?path="+rec.Path, nil)
	if code != 200 || string(body) != "start\nstop q\n" {
		t.Errorf("download via files: %d %q", code, body)
	}

	if code, _, _ := do(t, http.MethodDelete, ts.URL+"/desktop/recordings/"+rec.ID, nil); code != 204 {
		t.Errorf("delete: %d", code)
	}
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/desktop/recordings/" + rec.ID},
		{http.MethodGet, "/desktop/recordings/rec-../../etc"},
		{http.MethodDelete, "/desktop/recordings/" + rec.ID},
	} {
		if code, body, _ := do(t, c.method, ts.URL+c.path, nil); code != 404 {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	if code, _, _ := do(t, http.MethodPost, ts.URL+"/desktop/recordings", strings.NewReader(`{"framerate":61}`)); code != 400 {
		t.Errorf("invalid framerate: %d", code)
	}
}

func TestRecordingStartFailure(t *testing.T) {
	ff, _ := fakeCommand(t, `echo "Unknown input format: 'x11grab'" >&2; exit 1`)
	ts, _ := newTestServerWith(t, func(c *config) { c.FFmpeg = ff })
	code, body, _ := do(t, http.MethodPost, ts.URL+"/desktop/recordings", strings.NewReader(`{}`))
	if code != 500 || !strings.Contains(string(body), "x11grab") {
		t.Errorf("start: %d %s", code, body)
	}
	if _, body, _ := do(t, http.MethodGet, ts.URL+"/desktop/recordings", nil); strings.TrimSpace(string(body)) != "[]" {
		t.Errorf("list after failure: %s", body)
	}
}

// 再起動前から動作中のffmpegの代役, SIGINTで出力先へ書込み後に終了
func TestHelperRecordingProcess(t *testing.T) {
	if os.Getenv("AGENT_HELPER_FFMPEG") != "1" {
		t.Skip("helper process")
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT)
	<-sig
	os.WriteFile(os.Args[len(os.Args)-1], []byte("finalized"), 0o644)
	os.Exit(0)
}

func TestAdoptRecordingAfterRestart(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "rec-00000000000000ab.mp4")
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperRecordingProcess$", "--", out)
	cmd.Env = append(os.Environ(), "AGENT_HELPER_FFMPEG=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	time.Sleep(200 * time.Millisecond)

	ts, _, s := newTestServerFull(t, func(c *config) {
		c.FFmpeg = os.Args[0]
		c.RecordingsDir = dir
	})
	s.adoptRecordings()

	code, body, _ := do(t, http.MethodGet, ts.URL+"/desktop/recordings/rec-00000000000000ab", nil)
	if code != 200 || !strings.Contains(string(body), `"state":"recording"`) {
		t.Fatalf("adopted recording: %d %s", code, body)
	}
	code, body, _ = do(t, http.MethodPost, ts.URL+"/desktop/recordings/rec-00000000000000ab/stop", nil)
	if code != 200 || !strings.Contains(string(body), `"state":"stopped"`) {
		t.Fatalf("stop adopted: %d %s", code, body)
	}
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not exit")
	}
	if data, _ := os.ReadFile(out); string(data) != "finalized" {
		t.Errorf("output = %q", data)
	}
}

func TestPaste(t *testing.T) {
	dir := t.TempDir()
	clip := filepath.Join(dir, "clip")
	// 実xclip同様, 入力時は所有権保持のため常駐
	xclip, xlog := fakeCommand(t, "PATH='"+os.Getenv("PATH")+"'\n"+
		`if [ "$1" = -o ]; then [ -f `+clip+` ] && cat `+clip+`; exit 0; fi; cat > `+clip+`.tmp; mv `+clip+`.tmp `+clip+`; exec sleep 60`)
	xdo, dlog := fakeCommand(t, "")
	ts, _, s := newTestServerFull(t, func(c *config) {
		c.Xclip = xclip
		c.Xdotool = xdo
	})
	t.Cleanup(func() {
		if s.clip.owner != nil {
			s.clip.owner.Process.Kill()
		}
	})

	for _, c := range []struct {
		body string
		code int
	}{
		{`{"text":"日本語テスト é\n-x"}`, 204},
		{`{"text":"second","key":"Ctrl+Shift+V"}`, 204},
		{`{"text":""}`, 400},
		{`{"text":"a","key":"--help"}`, 400},
	} {
		if code, body, _ := do(t, http.MethodPost, ts.URL+"/desktop/paste", strings.NewReader(c.body)); code != c.code {
			t.Errorf("%s: %d %s", c.body, code, body)
		}
	}
	if data, _ := os.ReadFile(clip); string(data) != "second" {
		t.Errorf("clipboard = %q", data)
	}
	if got := readLog(t, dlog); strings.Join(got, "\n") != "key --clearmodifiers ctrl+v\nkey --clearmodifiers ctrl+shift+v" {
		t.Errorf("xdotool calls: %q", got)
	}
	inputs := 0
	for _, l := range readLog(t, xlog) {
		if strings.HasSuffix(l, "-i") {
			inputs++
		}
	}
	if inputs != 2 {
		t.Errorf("xclip input calls = %d", inputs)
	}
}
