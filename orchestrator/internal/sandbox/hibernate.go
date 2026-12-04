package sandbox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/chan-mai/sandbox-image/orchestrator/internal/firecracker"
)

// Gateway経由の起動完了待ち上限
const (
	wakeTimeout = 30 * time.Second
	bootTimeout = 60 * time.Second
)

func (m *Manager) Hibernate(ctx context.Context, id string) (VMStatus, error) {
	e, err := m.entry(id)
	if err != nil {
		return VMStatus{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := m.hibernate(ctx, e); err != nil {
		return VMStatus{}, err
	}
	return m.status(ctx, e, false), nil
}

// 呼び出し側でe.mu取得済み
func (m *Manager) hibernate(ctx context.Context, e *vmEntry) error {
	if !processAlive(e.vm.PID, e.dir) {
		return fmt.Errorf("vm %s is %s: %w", e.vm.ID, m.state(ctx, e), ErrConflict)
	}
	start := time.Now()
	c := m.client(e)
	info, err := c.Info(ctx)
	if err != nil {
		return err
	}
	running := info.State == firecracker.StateRunning
	if running {
		if err := c.Pause(ctx); err != nil {
			return err
		}
	}
	tmp := e.hibernatePath() + ".tmp"
	err = m.jailWritableDir(e, tmp)
	if err == nil {
		// chroot内の相対パス
		rel := filepath.Base(tmp)
		err = c.CreateSnapshot(ctx, firecracker.SnapshotCreateParams{
			SnapshotType: "Full",
			SnapshotPath: filepath.Join(rel, vmStateFile),
			MemFilePath:  filepath.Join(rel, memoryFile),
		})
	}
	if err != nil {
		os.RemoveAll(tmp)
		if running {
			if rerr := c.Resume(context.WithoutCancel(ctx)); rerr != nil {
				m.log.Error("resume after failed hibernate", "vm", e.vm.ID, "err", rerr)
			}
		}
		return err
	}
	// 休止イメージと稼働中VMの併存防止
	m.kill(e)
	if err := writeJSON(filepath.Join(e.dir, vmFile), e.vm); err != nil {
		return err
	}
	if err := os.Rename(tmp, e.hibernatePath()); err != nil {
		return err
	}
	m.log.Info("vm hibernated", "id", e.vm.ID, "elapsed", time.Since(start))
	return nil
}

// 呼び出し側でe.mu取得済み
func (m *Manager) wake(ctx context.Context, e *vmEntry) error {
	start := time.Now()
	if err := m.resumeFrom(ctx, e, e.hibernatePath()); err != nil {
		return err
	}
	// 再開後のディスク変更で休止イメージ無効, ハンドラはfd保持
	if err := os.RemoveAll(e.hibernatePath()); err != nil {
		m.kill(e)
		return err
	}
	if err := m.client(e).Resume(ctx); err != nil {
		m.kill(e)
		return err
	}
	m.syncGuestClock(ctx, e)
	m.log.Info("vm woke", "id", e.vm.ID, "elapsed", time.Since(start))
	return nil
}
