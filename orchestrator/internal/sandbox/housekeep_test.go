package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newHousekeepManager(t *testing.T) *Manager {
	t.Helper()
	m := newGenManager(t)
	if err := m.loadGenerations(context.Background(), fakeImage(t, "v1.0.0")); err != nil {
		t.Fatal(err)
	}
	return m
}

func addVM(t *testing.T, m *Manager, vm VM) *vmEntry {
	t.Helper()
	dir := filepath.Join(m.vmsDir(), vm.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	vm.Image = m.current.info
	if err := writeJSON(filepath.Join(dir, vmFile), vm); err != nil {
		t.Fatal(err)
	}
	e := &vmEntry{vm: vm, dir: dir}
	m.vms[vm.ID] = e
	return e
}

func addSnapshot(t *testing.T, m *Manager, s Snapshot) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(m.snapsDir(), s.ID), 0o755); err != nil {
		t.Fatal(err)
	}
	s.Image = m.current.info
	m.snaps[s.ID] = &s
}

func TestDeleteUnused(t *testing.T) {
	m := newHousekeepManager(t)
	now := time.Now()
	old := now.Add(-48 * time.Hour)
	recent := now.Add(-time.Hour)

	unrecorded := addVM(t, m, VM{ID: "vm-00000001"})
	addVM(t, m, VM{ID: "vm-00000002", InactiveSince: &old})
	addVM(t, m, VM{ID: "vm-00000003", InactiveSince: &recent})
	addVM(t, m, VM{ID: "vm-00000004", InactiveSince: &old, BaseBuilder: true})
	running := addVM(t, m, VM{ID: "vm-00000005", InactiveSince: &old})
	proc := fakeJailed(t, "vm-00000005")
	running.vm.PID = proc.Process.Pid
	addSnapshot(t, m, Snapshot{ID: "snap-00000001", CreatedAt: old})
	addSnapshot(t, m, Snapshot{ID: "snap-00000002", CreatedAt: old, LastUsedAt: &recent})
	addSnapshot(t, m, Snapshot{ID: "snap-00000003", CreatedAt: recent})

	m.deleteUnused(now)
	if len(m.vms) != 5 || len(m.snaps) != 3 {
		t.Fatalf("deleted with retention disabled: vms=%d snaps=%d", len(m.vms), len(m.snaps))
	}

	m.opts.DeleteUnused = 24 * time.Hour
	m.deleteUnused(now)
	for id, want := range map[string]bool{"vm-00000001": true, "vm-00000002": false, "vm-00000003": true, "vm-00000004": true, "vm-00000005": true} {
		if _, ok := m.vms[id]; ok != want {
			t.Errorf("%s kept = %v, want %v", id, ok, want)
		}
	}
	for id, want := range map[string]bool{"snap-00000001": false, "snap-00000002": true, "snap-00000003": true} {
		if _, ok := m.snaps[id]; ok != want {
			t.Errorf("%s kept = %v, want %v", id, ok, want)
		}
	}
	if _, err := os.Stat(filepath.Join(m.snapsDir(), "snap-00000001")); err == nil {
		t.Error("snapshot directory kept")
	}
	if running.vm.InactiveSince == nil {
		t.Error("inactive time of running vm cleared")
	}

	if unrecorded.vm.InactiveSince == nil || !unrecorded.vm.InactiveSince.Equal(now.UTC()) {
		t.Fatalf("inactive since = %v", unrecorded.vm.InactiveSince)
	}
	var saved VM
	if err := readJSON(filepath.Join(unrecorded.dir, vmFile), &saved); err != nil || saved.InactiveSince == nil || !saved.InactiveSince.Equal(now.UTC()) {
		t.Errorf("saved inactive since = %v %v", saved.InactiveSince, err)
	}
	m.deleteUnused(now.Add(25 * time.Hour))
	if _, ok := m.vms["vm-00000001"]; ok {
		t.Error("vm kept after retention from first detection")
	}
}

func TestMarkSnapshotUsed(t *testing.T) {
	m := newHousekeepManager(t)
	created := time.Now().Add(-time.Hour).UTC()
	addSnapshot(t, m, Snapshot{ID: "snap-00000001", CreatedAt: created})
	used := time.Now()
	m.markSnapshotUsed("snap-00000001", used)
	m.markSnapshotUsed("snap-000000ff", used)
	if s := m.snaps["snap-00000001"]; s.LastUsedAt == nil || !s.LastUsedAt.Equal(used.UTC()) {
		t.Fatalf("last used = %v", s.LastUsedAt)
	}
	var saved Snapshot
	if err := readJSON(filepath.Join(m.snapsDir(), "snap-00000001", snapshotFile), &saved); err != nil || saved.LastUsedAt == nil || !saved.CreatedAt.Equal(created) {
		t.Errorf("saved snapshot = %+v %v", saved, err)
	}
}

func TestDeleteOwner(t *testing.T) {
	m := newHousekeepManager(t)
	addVM(t, m, VM{ID: "vm-00000001", Owner: "bob"})
	addVM(t, m, VM{ID: "vm-00000002", Owner: "alice"})
	addSnapshot(t, m, Snapshot{ID: "snap-00000001", Owner: "bob"})
	addSnapshot(t, m, Snapshot{ID: "snap-00000002", Owner: "alice"})

	if err := m.DeleteOwner(""); err == nil {
		t.Error("empty owner accepted")
	}
	if err := m.DeleteOwner("bob"); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.vms["vm-00000001"]; ok {
		t.Error("vm of bob kept")
	}
	if _, ok := m.vms["vm-00000002"]; !ok {
		t.Error("vm of other owner deleted")
	}
	if _, ok := m.snaps["snap-00000001"]; ok {
		t.Error("snapshot of bob kept")
	}
	if _, ok := m.snaps["snap-00000002"]; !ok {
		t.Error("snapshot of other owner deleted")
	}
}
