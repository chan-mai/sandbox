package main

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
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
	xdo, log := fakeCommand(t, `if [ "$1" = type ]; then IFS= read -r l; printf '%s\n' "$l" >> `+stdinLog+`; fi`)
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
	}
	for _, c := range cases {
		if code, body, _ := do(t, http.MethodPost, ts.URL+c.path, strings.NewReader(c.body)); code != c.code {
			t.Errorf("%s %s: status %d, want %d: %s", c.path, c.body, code, c.code, body)
		}
	}
	want := []string{
		"mousemove --sync 10 20 click 1",
		"click --repeat 2 3",
		"mousemove --sync 1 2",
		"click --repeat 3 4 click --repeat 2 7",
		"type --clearmodifiers --file -",
		"type --clearmodifiers --file -",
		"key --clearmodifiers ctrl+l",
	}
	if got := readLog(t, log); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("xdotool calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if data, _ := os.ReadFile(stdinLog); string(data) != "-n hello\n\t~ !\n" {
		t.Errorf("type stdin = %q", data)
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
