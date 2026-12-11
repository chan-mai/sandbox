package sandbox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/chan-mai/sandbox/orchestrator/internal/firecracker"
)

// Gateway経由の起動完了待ち上限
const (
	wakeTimeout = 30 * time.Second
	bootTimeout = 60 * time.Second
)

func (m *Manager) Hibernate(ctx context.Context, id string) (VMStatus, error) {
	e, err := m.lockEntry(id)
	if err != nil {
		return VMStatus{}, err
	}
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
	if err := m.checkDisk(int64(e.vm.Shape.MemoryMiB) << 20); err != nil {
		return err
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
	tmp := e.hibernatePath() + tmpSuffix
	pending := e.hibernatePath() + pendingSuffix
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
	// ホスト電源断後の復帰用
	if err == nil {
		err = syncDir(tmp)
	}
	if err == nil {
		err = os.Rename(tmp, pending)
	}
	if err == nil {
		err = syncFile(e.dir)
	}
	if err != nil {
		os.RemoveAll(tmp)
		os.RemoveAll(pending)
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
	if err := os.Rename(pending, e.hibernatePath()); err != nil {
		return err
	}
	if err := syncFile(e.dir); err != nil {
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
	resuming := e.hibernatePath() + resumingSuffix
	if err := os.RemoveAll(resuming); err != nil {
		m.kill(e)
		return err
	}
	if err := os.Rename(e.hibernatePath(), resuming); err != nil {
		m.kill(e)
		return err
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), apiWaitTimeout)
	err := m.client(e).Resume(rctx)
	cancel()
	if err != nil {
		m.abortWake(e, resuming)
		return err
	}
	if err := os.RemoveAll(resuming); err != nil {
		m.log.Error("remove resumed hibernation image", "vm", e.vm.ID, "err", err)
	}
	m.syncGuestClock(ctx, e)
	m.log.Info("vm woke", "id", e.vm.ID, "elapsed", time.Since(start))
	return nil
}

const (
	tmpSuffix      = ".tmp"
	pendingSuffix  = ".pending"
	resumingSuffix = ".resuming"
)

// Paused時のみゲスト未実行, 休止イメージ再利用可
func (m *Manager) pausedNow(e *vmEntry) bool {
	ctx, cancel := context.WithTimeout(context.Background(), apiWaitTimeout)
	defer cancel()
	info, err := m.client(e).Info(ctx)
	return err == nil && info.State == firecracker.StatePaused
}

// 呼び出し側でe.mu取得済み
func (m *Manager) abortWake(e *vmEntry, resuming string) {
	paused := m.pausedNow(e)
	m.kill(e)
	if paused {
		if err := os.Rename(resuming, e.hibernatePath()); err == nil {
			m.log.Warn("resume failed before guest ran, vm stays hibernated", "vm", e.vm.ID)
			return
		}
	}
	m.log.Error("resume failed after guest may have run, discarding hibernation image", "vm", e.vm.ID)
	if err := os.RemoveAll(resuming); err != nil {
		m.log.Error("remove hibernation image", "vm", e.vm.ID, "err", err)
	}
}

// orchestrator異常終了時の休止, 復帰処理の回復, API受付前に実行
func (m *Manager) recoverHibernation(e *vmEntry) error {
	base := e.hibernatePath()
	if err := os.RemoveAll(base + tmpSuffix); err != nil {
		return err
	}
	// 再開済みの可能性, ディスクと不一致
	if err := os.RemoveAll(base + resumingSuffix); err != nil {
		return err
	}
	pending := base + pendingSuffix
	if _, err := os.Stat(pending); err == nil {
		// 書出し後はorchestrator以外再開不可
		if processAlive(e.vm.PID, e.dir) && m.pausedNow(e) {
			m.kill(e)
		}
		if processAlive(e.vm.PID, e.dir) {
			m.log.Warn("vm resumed after hibernation snapshot, discarding it", "vm", e.vm.ID)
			if err := os.RemoveAll(pending); err != nil {
				return err
			}
		} else {
			m.log.Info("completing interrupted hibernation", "vm", e.vm.ID)
			if err := os.Rename(pending, base); err != nil {
				return err
			}
		}
	}
	if processAlive(e.vm.PID, e.dir) {
		// 復帰後, 休止イメージ削除前の終了時
		return os.RemoveAll(base)
	}
	return nil
}

func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func syncDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if ent.Type().IsRegular() {
			if err := syncFile(filepath.Join(dir, ent.Name())); err != nil {
				return err
			}
		}
	}
	return syncFile(dir)
}
