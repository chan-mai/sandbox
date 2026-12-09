package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func newTestServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	return newTestServerWith(t, func(*config) {})
}

func newTestServerWith(t *testing.T, configure func(*config)) (*httptest.Server, string) {
	t.Helper()
	ts, home, _ := newTestServerFull(t, configure)
	return ts, home
}

func newTestServerFull(t *testing.T, configure func(*config)) (*httptest.Server, string, *server) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	home := t.TempDir()
	s := &server{
		cfg: config{
			Shell:      bash,
			Home:       home,
			Display:    ":0",
			JobsCgroup: t.TempDir(),
			Inhibitors: func(context.Context) ([]inhibitor, error) {
				return []inhibitor{{Who: "test", Why: "job", PID: 1}}, nil
			},
		},
		log:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		envs: &envStore{path: filepath.Join(t.TempDir(), "env.json"), vars: map[string]string{}},
	}
	configure(&s.cfg)
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	return ts, home, s
}

func do(t *testing.T, method, u string, body io.Reader) (int, []byte, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, u, body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, resp.Header
}

func runExec(t *testing.T, ts *httptest.Server, req map[string]any) (int, execResponse) {
	t.Helper()
	b, _ := json.Marshal(req)
	code, body, _ := do(t, http.MethodPost, ts.URL+"/exec", bytes.NewReader(b))
	var res execResponse
	if code == http.StatusOK {
		if err := json.Unmarshal(body, &res); err != nil {
			t.Fatalf("decode %s: %v", body, err)
		}
	}
	return code, res
}

func processGone(pid int) bool {
	for range 50 {
		if syscall.Kill(pid, 0) != nil {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func TestExecReturnsOutputAndExitCode(t *testing.T) {
	ts, home := newTestServer(t)
	dir := t.TempDir()
	code, res := runExec(t, ts, map[string]any{
		"command": `echo out; echo err >&2; cat; pwd; echo "$FOO $HOME"; exit 3`,
		"cwd":     dir,
		"env":     map[string]string{"FOO": "bar"},
		"stdin":   "in\n",
	})
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	want := "out\nin\n" + dir + "\nbar " + home + "\n"
	if res.ExitCode != 3 || res.Stdout != want || res.Stderr != "err\n" || res.TimedOut {
		t.Errorf("got %+v, want stdout %q", res, want)
	}
}

func TestExecTimeoutKillsProcessGroup(t *testing.T) {
	ts, _ := newTestServer(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	start := time.Now()
	_, res := runExec(t, ts, map[string]any{
		"command": "sleep 30 & echo $! > " + pidFile + "; wait",
		"timeout": "500ms",
	})
	if !res.TimedOut || res.ExitCode != -1 {
		t.Errorf("got %+v", res)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if !processGone(pid) {
		syscall.Kill(pid, syscall.SIGKILL)
		t.Error("background process survived timeout")
	}
}

func TestExecReturnsWhileBackgroundProcessHoldsOutput(t *testing.T) {
	ts, _ := newTestServer(t)
	start := time.Now()
	_, res := runExec(t, ts, map[string]any{"command": "sleep 30 & echo $!"})
	pid, _ := strconv.Atoi(strings.TrimSpace(res.Stdout))
	if pid > 0 {
		defer syscall.Kill(pid, syscall.SIGKILL)
	}
	if res.ExitCode != 0 || pid == 0 {
		t.Errorf("got %+v", res)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
	if syscall.Kill(pid, 0) != nil {
		t.Error("background process was killed after normal exit")
	}
}

func TestExecRejectsInvalidRequests(t *testing.T) {
	ts, _ := newTestServer(t)
	cases := []struct {
		req  map[string]any
		want int
	}{
		{map[string]any{}, http.StatusBadRequest},
		{map[string]any{"command": "true", "cwd": "relative"}, http.StatusBadRequest},
		{map[string]any{"command": "true", "cwd": "/nonexistent-dir"}, http.StatusNotFound},
		{map[string]any{"command": "true", "timeout": "-1s"}, http.StatusBadRequest},
		{map[string]any{"command": "true", "unknown": 1}, http.StatusBadRequest},
	}
	for _, c := range cases {
		if code, _ := runExec(t, ts, c.req); code != c.want {
			t.Errorf("%v: status = %d, want %d", c.req, code, c.want)
		}
	}
}

func filesURL(ts *httptest.Server, endpoint, path string, extra ...string) string {
	q := url.Values{"path": {path}}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	return ts.URL + endpoint + "?" + q.Encode()
}

func statOf(t *testing.T, ts *httptest.Server, path string) fileEntry {
	t.Helper()
	code, body, _ := do(t, http.MethodGet, filesURL(ts, "/stat", path), nil)
	if code != http.StatusOK {
		t.Fatalf("stat %s: %d %s", path, code, body)
	}
	var e fileEntry
	json.Unmarshal(body, &e)
	return e
}

func TestFiles(t *testing.T) {
	ts, _ := newTestServer(t)
	root := t.TempDir()
	file := filepath.Join(root, "a", "b.txt")

	if code, _, _ := do(t, http.MethodPut, filesURL(ts, "/files", file), strings.NewReader("hello")); code != http.StatusNoContent {
		t.Fatalf("put status = %d", code)
	}
	code, body, h := do(t, http.MethodGet, filesURL(ts, "/files", file), nil)
	if code != http.StatusOK || string(body) != "hello" || h.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("get file: %d %q %v", code, body, h)
	}

	code, body, _ = do(t, http.MethodGet, filesURL(ts, "/files", filepath.Join(root, "a")), nil)
	var list []fileEntry
	json.Unmarshal(body, &list)
	if code != http.StatusOK || len(list) != 1 || list[0].Name != "b.txt" || list[0].Type != "file" || list[0].Size != 5 || list[0].Mode != "0644" {
		t.Errorf("list: %d %s", code, body)
	}

	do(t, http.MethodPut, filesURL(ts, "/files", file, "mode", "0755"), strings.NewReader("x"))
	do(t, http.MethodPut, filesURL(ts, "/files", file), strings.NewReader("y"))
	if e := statOf(t, ts, file); e.Mode != "0755" || e.Size != 1 || e.Path != file {
		t.Errorf("mode not kept on overwrite: %+v", e)
	}

	sub := filepath.Join(root, "a", "c", "d")
	if code, _, _ := do(t, http.MethodPut, filesURL(ts, "/files", sub, "type", "directory"), nil); code != http.StatusNoContent {
		t.Errorf("mkdir status = %d", code)
	}
	if e := statOf(t, ts, sub); e.Type != "directory" {
		t.Errorf("mkdir: %+v", e)
	}
	if code, _, _ := do(t, http.MethodPut, filesURL(ts, "/files", sub), strings.NewReader("x")); code != http.StatusConflict {
		t.Errorf("write over directory status = %d", code)
	}

	link := filepath.Join(root, "link")
	os.Symlink(file, link)
	if e := statOf(t, ts, link); e.Type != "symlink" || e.Target != file {
		t.Errorf("symlink: %+v", e)
	}

	dir := filepath.Join(root, "a")
	if code, _, _ := do(t, http.MethodDelete, filesURL(ts, "/files", dir), nil); code != http.StatusConflict {
		t.Errorf("delete non-empty dir status = %d", code)
	}
	if code, _, _ := do(t, http.MethodDelete, filesURL(ts, "/files", dir, "recursive", "true"), nil); code != http.StatusNoContent {
		t.Errorf("recursive delete status = %d", code)
	}
	if code, _, _ := do(t, http.MethodGet, filesURL(ts, "/files", file), nil); code != http.StatusNotFound {
		t.Errorf("get deleted status = %d", code)
	}
	if code, _, _ := do(t, http.MethodGet, filesURL(ts, "/files", "relative"), nil); code != http.StatusBadRequest {
		t.Errorf("relative path status = %d", code)
	}
	if code, _, _ := do(t, http.MethodDelete, filesURL(ts, "/files", "/"), nil); code != http.StatusBadRequest {
		t.Errorf("delete / status = %d", code)
	}
}

func dialPTY(t *testing.T, ts *httptest.Server, query string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/pty?"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func TestPTYSizeAndExitCode(t *testing.T) {
	ts, _ := newTestServer(t)
	conn := dialPTY(t, ts, "cols=100&rows=30")
	defer conn.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageBinary, []byte("stty size; exit 7\n")); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v, output %q", err, out.String())
		}
		if typ == websocket.MessageBinary {
			out.Write(data)
			continue
		}
		var c ptyControl
		json.Unmarshal(data, &c)
		if c.Type != "exit" || c.ExitCode == nil || *c.ExitCode != 7 {
			t.Errorf("control = %s", data)
		}
		break
	}
	if !strings.Contains(out.String(), "30 100") {
		t.Errorf("output %q lacks terminal size", out.String())
	}
}

func TestPTYCloseKillsShell(t *testing.T) {
	ts, _ := newTestServer(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	conn := dialPTY(t, ts, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn.Write(ctx, websocket.MessageBinary, []byte("echo $$ > "+pidFile+"\n"))
	var pid int
	for range 100 {
		if b, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(b), "\n") {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("shell did not start")
	}
	conn.Close(websocket.StatusNormalClosure, "")
	if !processGone(pid) {
		syscall.Kill(pid, syscall.SIGKILL)
		t.Error("shell survived client close")
	}
}

func TestListJobsSkipsSelfAndExitedProcesses(t *testing.T) {
	sleep := exec.Command("sleep", "30")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	defer sleep.Process.Kill()
	exited := exec.Command("true")
	exited.Run()

	dir := t.TempDir()
	sub := filepath.Join(dir, "child")
	os.Mkdir(sub, 0o755)
	self := os.Getpid()
	os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(strconv.Itoa(self)+"\n"+strconv.Itoa(exited.Process.Pid)+"\n"), 0o644)
	os.WriteFile(filepath.Join(sub, "cgroup.procs"), []byte(strconv.Itoa(sleep.Process.Pid)+"\n"), 0o644)

	jobs, err := listJobs(dir, self)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].PID != sleep.Process.Pid || jobs[0].Command != "sleep 30" {
		t.Errorf("jobs = %+v", jobs)
	}
}

func TestParseInhibitorsKeepsIdleBlockOnly(t *testing.T) {
	data := `{"type":"a(ssssuu)","data":[[` +
		`["sleep","UPower","Pause device polling","delay",0,1052],` +
		`["handle-power-key:handle-suspend-key","xfce4-power-manager","keys","block",0,977],` +
		`["idle","test","job","block",0,1456],` +
		`["sleep:idle","player","video","block",1000,2000],` +
		`["idle","delayer","x","delay",0,3000]]]}`
	got, err := parseInhibitors([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Who != "test" || got[0].PID != 1456 || got[1].Who != "player" {
		t.Errorf("got %+v", got)
	}
	if got, err := parseInhibitors([]byte(`{"type":"a(ssssuu)","data":[[]]}`)); err != nil || len(got) != 0 {
		t.Errorf("empty: %+v %v", got, err)
	}
}

func TestReadCPUTimes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "stat")
	os.WriteFile(p, []byte("cpu  10 1 5 100 3 2 1 4 0 0\ncpu0 1 1 1 1 1 1 1 1 0 0\n"), 0o644)
	got, err := readCPUTimes(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Busy != 23 || got.Total != 126 {
		t.Errorf("got %+v", got)
	}
}

func TestActivityEndpoint(t *testing.T) {
	ts, _ := newTestServer(t)
	code, body, _ := do(t, http.MethodGet, ts.URL+"/activity", nil)
	var res activityResponse
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("%d %s", code, body)
	}
	if code != http.StatusOK || res.Jobs == nil || len(res.Jobs) != 0 || len(res.IdleInhibitors) != 1 || res.CPU.Total == 0 {
		t.Errorf("%d %s", code, body)
	}
}

func TestForward(t *testing.T) {
	ts, _ := newTestServer(t)
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		c, err := echo.Accept()
		if err != nil {
			return
		}
		io.Copy(c, c)
		c.Close()
	}()
	port := echo.Addr().(*net.TCPAddr).Port

	conn, err := net.Dial("tcp", strings.TrimPrefix(ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET /forward?port=%d HTTP/1.1\r\nHost: agent\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\nhello", port)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	conn.(*net.TCPConn).CloseWrite()
	got, err := io.ReadAll(br)
	if err != nil || string(got) != "hello" {
		t.Errorf("echo = %q, %v", got, err)
	}

	res, err := http.Get(ts.URL + "/forward?port=1")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("without upgrade: %d", res.StatusCode)
	}
}

func dialProcess(t *testing.T, ts *httptest.Server, query url.Values) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/process?"+query.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func TestProcessRelaysBinaryStdioAndExitCode(t *testing.T) {
	ts, _ := newTestServer(t)
	conn := dialProcess(t, ts, url.Values{"argv": {"bash", "-c", "cat; echo err >&2; exit 5"}})
	defer conn.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	input := make([]byte, 256*1024)
	for i := range input {
		input[i] = byte(i)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, input); err != nil {
		t.Fatal(err)
	}
	conn.Write(ctx, websocket.MessageText, []byte(`{"type":"close_stdin"}`))
	var stdout, stderr bytes.Buffer
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if typ == websocket.MessageBinary {
			switch data[0] {
			case processStdout:
				stdout.Write(data[1:])
			case processStderr:
				stderr.Write(data[1:])
			default:
				t.Fatalf("stream byte %d", data[0])
			}
			continue
		}
		var c processControl
		json.Unmarshal(data, &c)
		if c.Type != "exit" || c.ExitCode == nil || *c.ExitCode != 5 {
			t.Errorf("control = %s", data)
		}
		break
	}
	if !bytes.Equal(stdout.Bytes(), input) {
		t.Errorf("stdout differs from input: %d bytes", stdout.Len())
	}
	if stderr.String() != "err\n" {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestProcessCloseKillsProcessGroup(t *testing.T) {
	ts, _ := newTestServer(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	conn := dialProcess(t, ts, url.Values{"argv": {"bash", "-c", "sleep 60 & echo $! > " + pidFile + "; wait"}})
	var pid int
	for range 100 {
		if b, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(b), "\n") {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("process did not start")
	}
	conn.Close(websocket.StatusNormalClosure, "")
	if !processGone(pid) {
		syscall.Kill(pid, syscall.SIGKILL)
		t.Error("child survived client close")
	}
}

func TestProcessRejectsMissingArgvAndBadEnv(t *testing.T) {
	ts, _ := newTestServer(t)
	for _, q := range []url.Values{{}, {"argv": {"true"}, "env": {"NOEQUALS"}}, {"argv": {"true"}, "cwd": {"relative"}}} {
		if code, _, _ := do(t, http.MethodGet, ts.URL+"/process?"+q.Encode(), nil); code != http.StatusBadRequest {
			t.Errorf("%v: status = %d", q, code)
		}
	}
}
