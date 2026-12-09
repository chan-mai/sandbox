package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func putEnvReq(t *testing.T, url, method, body string) (int, envResponse, string) {
	t.Helper()
	code, b, _ := do(t, method, url+"/env", bytes.NewReader([]byte(body)))
	var res envResponse
	if code == http.StatusOK {
		if err := json.Unmarshal(b, &res); err != nil {
			t.Fatalf("decode %s: %v", b, err)
		}
	}
	return code, res, string(b)
}

func TestEnvAppliedToExec(t *testing.T) {
	// systemctlの呼出しを記録
	dir := t.TempDir()
	logFile := filepath.Join(dir, "calls")
	fake := filepath.Join(dir, "systemctl")
	os.WriteFile(fake, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+logFile+"\n"), 0o755)
	ts, _, s := newTestServerFull(t, func(c *config) {
		c.Systemctl = fake
		c.DesktopUnits = []desktopUnit{{"root", "xfce-session.service"}, {"browser", "chromium.service"}}
	})
	code, res, body := putEnvReq(t, ts.URL, http.MethodPut, `{"env":{"API_TOKEN":"secret","MULTI":"a\nb"},"restart_desktop":true}`)
	if code != http.StatusOK || !slices.Equal(res.Keys, []string{"API_TOKEN", "MULTI"}) {
		t.Fatalf("put: %d %s", code, body)
	}
	_, out := runExec(t, ts, map[string]any{"command": `printf '%s|%s|%s' "$API_TOKEN" "$MULTI" "$OVERRIDE"`, "env": map[string]string{"OVERRIDE": "x"}})
	if out.Stdout != "secret|a\nb|x" {
		t.Errorf("exec stdout %q", out.Stdout)
	}
	// 実行単位の指定が優先
	_, out = runExec(t, ts, map[string]any{"command": `printf %s "$API_TOKEN"`, "env": map[string]string{"API_TOKEN": "per-exec"}})
	if out.Stdout != "per-exec" {
		t.Errorf("per-exec override %q", out.Stdout)
	}
	code, res, body = putEnvReq(t, ts.URL, http.MethodPatch, `{"env":{"MULTI":null,"NEW":"1"}}`)
	if code != http.StatusOK || !slices.Equal(res.Keys, []string{"API_TOKEN", "NEW"}) {
		t.Fatalf("patch: %d %s", code, body)
	}
	_, out = runExec(t, ts, map[string]any{"command": `printf '%s|%s' "${MULTI-unset}" "$NEW"`})
	if out.Stdout != "unset|1" {
		t.Errorf("after patch %q", out.Stdout)
	}
	saved, _ := os.ReadFile(s.envs.path)
	if string(saved) != `{"API_TOKEN":"secret","NEW":"1"}` {
		t.Errorf("saved %s", saved)
	}
	calls, _ := os.ReadFile(logFile)
	want := strings.Join([]string{
		"--user -M root@ set-environment API_TOKEN=secret MULTI=a\nb",
		"--user -M browser@ set-environment API_TOKEN=secret MULTI=a\nb",
		"--user -M root@ try-restart xfce-session.service",
		"--user -M browser@ try-restart chromium.service",
		"--user -M root@ unset-environment MULTI",
		"--user -M root@ set-environment API_TOKEN=secret NEW=1",
		"--user -M browser@ unset-environment MULTI",
		"--user -M browser@ set-environment API_TOKEN=secret NEW=1",
	}, "\n") + "\n"
	if string(calls) != want {
		t.Errorf("systemctl calls:\n%s\nwant:\n%s", calls, want)
	}
	// 同じ値の再設定では再起動なし
	os.Remove(logFile)
	putEnvReq(t, ts.URL, http.MethodPut, `{"env":{"API_TOKEN":"secret","NEW":"1"},"restart_desktop":true}`)
	if calls, _ := os.ReadFile(logFile); strings.Contains(string(calls), "try-restart") {
		t.Errorf("restarted without change: %s", calls)
	}
	// 再起動後に保存内容を再読込
	st, err := loadEnvStore(s.envs.path)
	if err != nil || st.vars["NEW"] != "1" {
		t.Errorf("reload: %v %v", st.vars, err)
	}
}

func TestEnvValidation(t *testing.T) {
	ts, _ := newTestServer(t)
	for _, body := range []string{
		`{"env":{"1BAD":"x"}}`,
		`{"env":{"HOME":"/tmp"}}`,
		`{"env":{"A":"x\u0000y"}}`,
		`{"env":{"A":"x\u001by"}}`,
		`{"env":{"A":null}}`,
		`{"env":{"A":"` + strings.Repeat("x", maxEnvValue+1) + `"}}`,
		`{"env":{},"unknown":1}`,
	} {
		if code, _, b := putEnvReq(t, ts.URL, http.MethodPut, body); code != http.StatusBadRequest {
			t.Errorf("%.60s: %d %s", body, code, b)
		}
	}
}

func TestRestoreDesktopEnvAfterBoot(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "calls")
	fake := filepath.Join(dir, "systemctl")
	// 初回はユーザマネージャ未起動として失敗
	os.WriteFile(fake, []byte("#!/bin/sh\nif [ ! -f "+dir+"/up ]; then touch "+dir+"/up; exit 1; fi\nprintf '%s\\n' \"$*\" >> "+logFile+"\n"), 0o755)
	marker := filepath.Join(dir, "run", "applied")
	_, _, s := newTestServerFull(t, func(c *config) {
		c.Systemctl = fake
		c.DesktopUnits = []desktopUnit{{"root", "xfce-session.service"}}
		c.EnvApplied = marker
	})
	s.envs.vars = map[string]string{"A": "1"}
	s.restoreDesktopEnv(t.Context())
	calls, _ := os.ReadFile(logFile)
	if string(calls) != "--user -M root@ set-environment A=1\n--user -M root@ try-restart xfce-session.service\n" {
		t.Errorf("calls %q", calls)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("marker: %v", err)
	}
	// エージェント再起動時は再適用なし
	os.Remove(logFile)
	s.restoreDesktopEnv(t.Context())
	if _, err := os.Stat(logFile); err == nil {
		t.Error("reapplied with marker present")
	}
}
