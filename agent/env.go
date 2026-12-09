package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxEnvVars  = 128
	maxEnvKey   = 128
	maxEnvValue = 32 << 10
	maxEnvTotal = 256 << 10
	envTimeout  = 30 * time.Second
)

var (
	envKeyRegexp = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// エージェント, デスクトップの動作に必要
	reservedEnv = []string{"HOME", "USER", "LOGNAME", "SHELL", "PATH", "DISPLAY", "XAUTHORITY", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"}
)

// systemdのユーザマネージャへ設定, unitは更新時に再起動
type desktopUnit struct {
	User string
	Unit string
}

// VM単位の環境変数, エージェント再起動時に再読込
type envStore struct {
	mu   sync.Mutex
	path string
	vars map[string]string
}

func parseDesktopUnits(s string) ([]desktopUnit, error) {
	var out []desktopUnit
	for p := range strings.SplitSeq(s, ",") {
		if p == "" {
			continue
		}
		user, unit, ok := strings.Cut(p, ":")
		if !ok || user == "" || unit == "" {
			return nil, fmt.Errorf("invalid desktop unit %q, use user:unit", p)
		}
		out = append(out, desktopUnit{User: user, Unit: unit})
	}
	return out, nil
}

func loadEnvStore(path string) (*envStore, error) {
	st := &envStore{path: path, vars: map[string]string{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &st.vars); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return st, nil
}

func (st *envStore) snapshot() map[string]string {
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return maps.Clone(st.vars)
}

func (st *envStore) save(vars map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(st.path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(vars)
	if err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, st.path)
}

func validateEnv(vars map[string]*string) error {
	if len(vars) > maxEnvVars {
		return errBadRequest(fmt.Sprintf("at most %d environment variables are allowed", maxEnvVars))
	}
	for k, v := range vars {
		if len(k) > maxEnvKey || !envKeyRegexp.MatchString(k) {
			return errBadRequest(fmt.Sprintf("invalid environment variable name %q", k))
		}
		if slices.Contains(reservedEnv, k) {
			return errBadRequest(fmt.Sprintf("environment variable %s cannot be set", k))
		}
		if v != nil && !validEnvValue(*v) {
			return errBadRequest(fmt.Sprintf("environment variable %s: value must be valid UTF-8 up to %d bytes without control characters other than tab and newline", k, maxEnvValue))
		}
	}
	return nil
}

// systemdのset-environmentの制約と一致
func validEnvValue(v string) bool {
	if len(v) > maxEnvValue || !utf8.ValidString(v) {
		return false
	}
	return !strings.ContainsFunc(v, func(r rune) bool { return (r < 0x20 && r != '\t' && r != '\n') || r == 0x7f })
}

type envRequest struct {
	// nullで削除, PATCHのみ
	Env map[string]*string `json:"env"`
	// 値の変更時にデスクトップのunitを再起動
	RestartDesktop bool `json:"restart_desktop"`
}

type envResponse struct {
	Keys []string `json:"keys"`
}

// PUTは置換, PATCHは指定キーのみ更新
func (s *server) putEnv(w http.ResponseWriter, r *http.Request) {
	var req envRequest
	if err := decodeInput(w, r, &req); err != nil {
		s.writeError(w, err)
		return
	}
	replace := r.Method == http.MethodPut
	if replace && slices.Contains(slices.Collect(maps.Values(req.Env)), nil) {
		s.writeError(w, errBadRequest("null values are allowed only in PATCH"))
		return
	}
	if err := validateEnv(req.Env); err != nil {
		s.writeError(w, err)
		return
	}
	st := s.envs
	st.mu.Lock()
	defer st.mu.Unlock()
	next := map[string]string{}
	if !replace {
		next = maps.Clone(st.vars)
	}
	for k, v := range req.Env {
		if v == nil {
			delete(next, k)
		} else {
			next[k] = *v
		}
	}
	total := 0
	for k, v := range next {
		total += len(k) + len(v)
	}
	if len(next) > maxEnvVars || total > maxEnvTotal {
		s.writeError(w, errBadRequest(fmt.Sprintf("environment variables must be at most %d entries and %d bytes in total", maxEnvVars, maxEnvTotal)))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), envTimeout)
	defer cancel()
	// 失敗時は保存せず再試行で同じ差分を適用
	if err := s.applyDesktopEnv(ctx, st.vars, next, req.RestartDesktop); err != nil {
		s.writeError(w, err)
		return
	}
	if err := st.save(next); err != nil {
		s.writeError(w, err)
		return
	}
	st.vars = next
	if err := writeMarker(s.cfg.EnvApplied); err != nil {
		s.log.Warn("write environment marker", "err", err)
	}
	keys := slices.Sorted(maps.Keys(next))
	if keys == nil {
		keys = []string{}
	}
	writeJSON(w, http.StatusOK, envResponse{Keys: keys})
}

func (s *server) applyDesktopEnv(ctx context.Context, old, next map[string]string, restart bool) error {
	var unset, set []string
	for k := range old {
		if _, ok := next[k]; !ok {
			unset = append(unset, k)
		}
	}
	for k, v := range next {
		set = append(set, k+"="+v)
	}
	slices.Sort(unset)
	slices.Sort(set)
	changed := !maps.Equal(old, next)
	for _, u := range s.cfg.DesktopUnits {
		if len(unset) > 0 {
			if err := s.systemctlUser(ctx, u.User, append([]string{"unset-environment"}, unset...)...); err != nil {
				return err
			}
		}
		if len(set) > 0 {
			if err := s.systemctlUser(ctx, u.User, append([]string{"set-environment"}, set...)...); err != nil {
				return err
			}
		}
	}
	if !restart || !changed {
		return nil
	}
	for _, u := range s.cfg.DesktopUnits {
		if err := s.systemctlUser(ctx, u.User, "try-restart", u.Unit); err != nil {
			return err
		}
	}
	return nil
}

// コールドブート後, ユーザマネージャの起動を待って再設定
func (s *server) restoreDesktopEnv(ctx context.Context) {
	marker := s.cfg.EnvApplied
	if marker == "" || len(s.envs.snapshot()) == 0 || len(s.cfg.DesktopUnits) == 0 {
		return
	}
	var err error
	for range 120 {
		err = s.restoreDesktopEnvOnce(ctx, marker)
		if err == nil {
			return
		}
		if err == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	s.log.Error("restore desktop environment", "err", err)
}

func (s *server) restoreDesktopEnvOnce(ctx context.Context, marker string) error {
	// API更新との競合防止
	s.envs.mu.Lock()
	defer s.envs.mu.Unlock()
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, envTimeout)
	defer cancel()
	if err := s.applyDesktopEnv(ctx, nil, s.envs.vars, true); err != nil {
		return err
	}
	return writeMarker(marker)
}

func writeMarker(path string) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, nil, 0o600)
}

func (s *server) systemctlUser(ctx context.Context, user string, args ...string) error {
	cmd := exec.CommandContext(ctx, s.cfg.Systemctl, append([]string{"--user", "-M", user + "@"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		// 値を含む引数の出力防止
		return fmt.Errorf("systemctl --user -M %s@ %s: %w: %s", user, args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}
