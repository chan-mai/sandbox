package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/chan-mai/sandbox/orchestrator/internal/logfile"
)

const housekeepInterval = 10 * time.Minute

func (m *Manager) housekeepLoop() {
	t := time.NewTicker(housekeepInterval)
	defer t.Stop()
	for range t.C {
		m.rotateLogs()
		m.deleteUnused(time.Now())
	}
}

func (m *Manager) entries() []*vmEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*vmEntry, 0, len(m.vms))
	for _, e := range m.vms {
		out = append(out, e)
	}
	return out
}

func (m *Manager) rotateLogs() {
	for _, e := range m.entries() {
		e.mu.Lock()
		if !e.deleted {
			for _, name := range []string{consoleLog, uffdLog} {
				if err := logfile.Rotate(filepath.Join(e.dir, name), logfile.MaxSize); err != nil {
					m.log.Warn("rotate vm log", "vm", e.vm.ID, "file", name, "err", err)
				}
			}
		}
		e.mu.Unlock()
	}
}

func (m *Manager) deleteUnused(now time.Time) {
	if m.opts.DeleteUnused <= 0 {
		return
	}
	cutoff := now.Add(-m.opts.DeleteUnused)
	deleted := false
	for _, e := range m.entries() {
		if e.vm.BaseBuilder {
			continue
		}
		if m.discardIf(e, func() bool { return m.inactiveBefore(e, now, cutoff) }) {
			m.log.Info("unused vm deleted", "id", e.vm.ID, "inactive_since", e.vm.InactiveSince)
			deleted = true
		}
	}
	m.snapMu.Lock()
	for id, s := range m.snaps {
		last := s.CreatedAt
		if s.LastUsedAt != nil && s.LastUsedAt.After(last) {
			last = *s.LastUsedAt
		}
		if !last.Before(cutoff) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(m.snapsDir(), id)); err != nil {
			m.log.Error("delete unused snapshot", "id", id, "err", err)
			continue
		}
		delete(m.snaps, id)
		m.log.Info("unused snapshot deleted", "id", id, "last_used_at", last)
		deleted = true
	}
	m.snapMu.Unlock()
	if deleted {
		m.pruneImages()
	}
}

// 呼び出し側でe.mu取得済み
func (m *Manager) inactiveBefore(e *vmEntry, now, cutoff time.Time) bool {
	if processAlive(e.vm.PID, e.dir) {
		return false
	}
	if e.vm.InactiveSince == nil {
		next := e.vm
		t := now.UTC()
		next.InactiveSince = &t
		if err := writeJSON(filepath.Join(e.dir, vmFile), next); err != nil {
			m.log.Error("record vm inactive time", "vm", e.vm.ID, "err", err)
			return false
		}
		e.vm = next
		return false
	}
	return e.vm.InactiveSince.Before(cutoff)
}

func (m *Manager) markSnapshotUsed(id string, now time.Time) {
	m.snapMu.Lock()
	defer m.snapMu.Unlock()
	s, ok := m.snaps[id]
	if !ok {
		return
	}
	next := *s
	t := now.UTC()
	next.LastUsedAt = &t
	if err := writeJSON(filepath.Join(m.snapsDir(), id, snapshotFile), next); err != nil {
		m.log.Error("record snapshot use", "snapshot", id, "err", err)
		return
	}
	*s = next
}

// ユーザ削除用
func (m *Manager) DeleteOwner(owner string) error {
	if owner == "" {
		return fmt.Errorf("owner is required: %w", ErrInvalid)
	}
	for _, e := range m.entries() {
		if e.vm.BaseBuilder {
			continue
		}
		if m.discardIf(e, func() bool { return e.vm.Owner == owner }) {
			m.log.Info("vm of deleted owner deleted", "id", e.vm.ID, "owner", owner)
		}
	}
	var errs []error
	m.snapMu.Lock()
	for id, s := range m.snaps {
		if s.Owner != owner {
			continue
		}
		if err := os.RemoveAll(filepath.Join(m.snapsDir(), id)); err != nil {
			errs = append(errs, err)
			continue
		}
		delete(m.snaps, id)
		m.log.Info("snapshot of deleted owner deleted", "id", id, "owner", owner)
	}
	m.snapMu.Unlock()
	m.pruneImages()
	return errors.Join(errs...)
}
