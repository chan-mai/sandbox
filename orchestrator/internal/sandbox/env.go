package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// ゲストエージェントの検証と一致
const (
	maxEnvVars  = 128
	maxEnvKey   = 128
	maxEnvValue = 32 << 10
	maxEnvTotal = 256 << 10
)

var (
	envKeyRegexp = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	reservedEnv  = []string{"HOME", "USER", "LOGNAME", "SHELL", "PATH", "DISPLAY", "XAUTHORITY", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"}
)

// nullの値は削除, patch時のみ指定可
func ValidateEnv(vars map[string]*string, patch bool) error {
	if len(vars) > maxEnvVars {
		return fmt.Errorf("at most %d environment variables are allowed: %w", maxEnvVars, ErrInvalid)
	}
	total := 0
	for k, v := range vars {
		if len(k) > maxEnvKey || !envKeyRegexp.MatchString(k) {
			return fmt.Errorf("invalid environment variable name %q: %w", k, ErrInvalid)
		}
		if slices.Contains(reservedEnv, k) {
			return fmt.Errorf("environment variable %s cannot be set: %w", k, ErrInvalid)
		}
		if v == nil {
			if !patch {
				return fmt.Errorf("environment variable %s: null is allowed only when updating partially: %w", k, ErrInvalid)
			}
			continue
		}
		if !validEnvValue(*v) {
			return fmt.Errorf("environment variable %s: value must be valid UTF-8 up to %d bytes without control characters other than tab and newline: %w", k, maxEnvValue, ErrInvalid)
		}
		total += len(k) + len(*v)
	}
	if total > maxEnvTotal {
		return fmt.Errorf("environment variables must be at most %d bytes in total: %w", maxEnvTotal, ErrInvalid)
	}
	return nil
}

func validEnvValue(v string) bool {
	if len(v) > maxEnvValue || !utf8.ValidString(v) {
		return false
	}
	return !strings.ContainsFunc(v, func(r rune) bool { return (r < 0x20 && r != '\t' && r != '\n') || r == 0x7f })
}

func envPointers(vars map[string]string) map[string]*string {
	out := make(map[string]*string, len(vars))
	for k, v := range vars {
		out[k] = &v
	}
	return out
}

type agentStatusError struct {
	code int
	msg  string
}

func (e *agentStatusError) Error() string {
	return fmt.Sprintf("guest agent: %d %s", e.code, e.msg)
}

// 4xx以外の失敗はゲスト起動中として再試行
func callEnv(ctx context.Context, uds, method string, vars map[string]*string, restart bool) ([]string, error) {
	body, err := json.Marshal(map[string]any{"env": vars, "restart_desktop": restart})
	if err != nil {
		return nil, err
	}
	for {
		keys, err := callEnvOnce(ctx, uds, method, body)
		var se *agentStatusError
		if err == nil || errors.As(err, &se) && se.code < 500 {
			return keys, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("set guest environment: %w", err)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func callEnvOnce(ctx context.Context, uds, method string, body []byte) ([]string, error) {
	conn, err := DialVsock(ctx, uds, AgentPort)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	req, err := http.NewRequest(method, "http://localhost/env", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := req.Write(conn); err != nil {
		return nil, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if json.Unmarshal(b, &e) != nil || e.Error == "" {
			e.Error = resp.Status
		}
		return nil, &agentStatusError{code: resp.StatusCode, msg: e.Error}
	}
	var out struct {
		Keys []string `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Keys, nil
}

func envError(err error) error {
	var se *agentStatusError
	switch {
	case errors.As(err, &se) && se.code == http.StatusBadRequest:
		return fmt.Errorf("%s: %w", se.msg, ErrInvalid)
	case errors.As(err, &se) && (se.code == http.StatusNotFound || se.code == http.StatusMethodNotAllowed):
		return fmt.Errorf("guest agent of this image does not support environment variables: %w", ErrConflict)
	}
	return err
}

// 作成, 復元直後の適用, 値の変更時はデスクトップを再起動
func (m *Manager) initEnv(ctx context.Context, id string, vars map[string]string, restored bool) error {
	e, err := m.lockEntry(id)
	if err != nil {
		return err
	}
	uds := filepath.Join(e.dir, vsockSocket)
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, bootTimeout)
	defer cancel()
	keys, err := callEnv(ctx, uds, http.MethodPut, envPointers(vars), true)
	var se *agentStatusError
	// 未対応の旧イメージのスナップショットは空の指定のみ許可
	if restored && len(vars) == 0 && errors.As(err, &se) && (se.code == http.StatusNotFound || se.code == http.StatusMethodNotAllowed) {
		return nil
	}
	if err != nil {
		return envError(err)
	}
	return m.saveEnvKeys(id, keys)
}

func (m *Manager) saveEnvKeys(id string, keys []string) error {
	e, err := m.lockEntry(id)
	if err != nil {
		return err
	}
	defer e.mu.Unlock()
	next := e.vm
	next.EnvKeys = keys
	if len(keys) == 0 {
		next.EnvKeys = nil
	}
	if err := writeJSON(filepath.Join(e.dir, vmFile), next); err != nil {
		return err
	}
	e.vm = next
	return nil
}

// replace時は全体を置換, 以外はnullで削除
func (m *Manager) SetEnv(ctx context.Context, id string, vars map[string]*string, replace bool) (VMStatus, error) {
	if err := ValidateEnv(vars, !replace); err != nil {
		return VMStatus{}, err
	}
	uds, err := m.EnsureRunning(ctx, id)
	if err != nil {
		return VMStatus{}, err
	}
	method := http.MethodPatch
	if replace {
		method = http.MethodPut
	}
	ctx, cancel := context.WithTimeout(ctx, wakeTimeout)
	defer cancel()
	keys, err := callEnv(ctx, uds, method, vars, false)
	if err != nil {
		return VMStatus{}, envError(err)
	}
	if err := m.saveEnvKeys(id, keys); err != nil {
		return VMStatus{}, err
	}
	return m.Get(ctx, id, false)
}
