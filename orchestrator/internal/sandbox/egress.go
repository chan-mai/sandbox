package sandbox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/chan-mai/sandbox/orchestrator/internal/egress"
)

const (
	// ゲストのNix設定で配置
	guestCACommand = "/run/current-system/sw/bin/sandbox-egress-ca"
	guestCATimeout = 3 * time.Minute
)

func (m *Manager) setEgress(id string, pol *egress.Policy) {
	if m.opts.Egress != nil {
		m.opts.Egress.SetPolicy(id, pol)
	}
}

// nilで全通信拒否
func (m *Manager) SetEgress(id string, pol *egress.Policy) error {
	if _, err := m.entry(id); err != nil {
		return err
	}
	if m.opts.Egress == nil {
		return fmt.Errorf("egress control is disabled: %w", ErrConflict)
	}
	return m.opts.Egress.SetPolicy(id, pol)
}

func (m *Manager) EgressLogs(id string, limit int) ([]egress.LogEntry, error) {
	e, err := m.entry(id)
	if err != nil {
		return nil, err
	}
	return egress.ReadLogs(filepath.Join(e.dir, egressLogFile), limit)
}

// 起動時, 既存VMの規則更新とプロキシへの登録
func (m *Manager) updateNetworks() {
	m.mu.Lock()
	entries := make([]*vmEntry, 0, len(m.vms))
	for _, e := range m.vms {
		entries = append(entries, e)
	}
	m.mu.Unlock()
	for _, e := range entries {
		e.mu.Lock()
		gen, err := m.genOf(e.vm.Image)
		if err == nil && !e.deleted && gen.img.Network != nil && e.vm.NetIndex != 0 {
			ns := netnsName(e.vm.ID)
			if _, serr := os.Stat("/run/netns/" + ns); serr == nil {
				if err := applyNetnsRules(gen.img.Network, ns, e.vm.NetIndex); err != nil {
					m.log.Error("update network rules", "vm", e.vm.ID, "err", err)
				}
			}
			m.registerEgress(e)
		}
		e.mu.Unlock()
	}
}

// ゲストエージェントの起動待ちを含む
func (m *Manager) ensureGuestCA(id string) {
	if m.opts.Egress == nil || m.opts.Egress.RootPEM() == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), guestCATimeout)
	defer cancel()
	for {
		e, err := m.entry(id)
		if err != nil {
			return
		}
		err = m.installGuestCA(ctx, e)
		if err == nil {
			return
		}
		var ee *guestExecError
		if errors.As(err, &ee) {
			m.log.Warn("install egress ca in guest", "vm", id, "err", err)
			return
		}
		select {
		case <-ctx.Done():
			m.log.Warn("install egress ca in guest", "vm", id, "err", err)
			return
		case <-time.After(2 * time.Second):
		}
	}
}

type guestExecError struct {
	code   int
	stderr string
}

func (e *guestExecError) Error() string {
	return fmt.Sprintf("exit code %d: %s", e.code, e.stderr)
}

func (m *Manager) installGuestCA(ctx context.Context, e *vmEntry) error {
	root := m.opts.Egress.RootPEM()
	if root == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var res struct {
		ExitCode int    `json:"exit_code"`
		Stderr   string `json:"stderr"`
	}
	err := doJSON(ctx, filepath.Join(e.dir, vsockSocket), AgentPort, http.MethodPost, "/exec",
		map[string]string{"command": guestCACommand, "stdin": string(root), "timeout": "60s"}, &res)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return &guestExecError{code: res.ExitCode, stderr: res.Stderr}
	}
	return nil
}

// ルートCA変更時, 旧ベーススナップショットは次回起動時に削除
func (m *Manager) rebuildBases() {
	m.baseMu.Lock()
	clear(m.bases)
	m.baseMu.Unlock()
	m.log.Info("egress root ca changed, rebuilding base snapshots")
	m.ensureBase(m.allowedShapes()[0])
}
