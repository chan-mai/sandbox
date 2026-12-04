package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	cgroupRoot          = "/sys/fs/cgroup"
	cpuPeriod           = 100000
	cgroupRemoveTimeout = 2 * time.Second
	// 超過時は回収と遅延のみ, OOM killなし
	memoryHighOverheadMiB = 512
	// スナップショット書出し中のdirtyページ分
	memoryMaxOverheadMiB = 1536
	// vCPU, VMM, API, I/Oスレッド合計の上限
	vmPidsMax = 128
)

var cgroupControllers = []string{"cpu", "memory", "pids"}

// 子cgroupでの制御対象有効化, 親自身はプロセス非所属
func (m *Manager) setupCgroupParent() error {
	if m.opts.CgroupParent == "" {
		return nil
	}
	parent := filepath.Join(cgroupRoot, m.opts.CgroupParent)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	enable := "+" + strings.Join(cgroupControllers, " +")
	for _, dir := range []string{cgroupRoot, parent} {
		if err := os.WriteFile(filepath.Join(dir, "cgroup.subtree_control"), []byte(enable), 0o644); err != nil {
			return fmt.Errorf("enable cgroup controllers in %s: %w", dir, err)
		}
	}
	return nil
}

func (m *Manager) vmCgroup(id string) string {
	return filepath.Join(cgroupRoot, m.opts.CgroupParent, id)
}

// 終了済みVMの空cgroup, jailerの再作成失敗回避
func (m *Manager) removeCgroup(id string) {
	if m.opts.CgroupParent == "" {
		return
	}
	// 回収前のゾンビ残存中はEBUSY
	deadline := time.Now().Add(cgroupRemoveTimeout)
	for {
		err := os.Remove(m.vmCgroup(id))
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return
		}
		if !errors.Is(err, syscall.EBUSY) || time.Now().After(deadline) {
			m.log.Warn("remove vm cgroup", "vm", id, "err", err)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// 削除済み, 停止中VMの残存cgroup
func (m *Manager) pruneCgroups() {
	if m.opts.CgroupParent == "" {
		return
	}
	entries, err := os.ReadDir(filepath.Join(cgroupRoot, m.opts.CgroupParent))
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !ent.IsDir() || !validID("vm", ent.Name()) {
			continue
		}
		m.mu.Lock()
		e, ok := m.vms[ent.Name()]
		m.mu.Unlock()
		if ok && processAlive(e.vm.PID, e.dir) {
			continue
		}
		m.removeCgroup(ent.Name())
	}
}

// memory_hugetlb_accounting有効時はhugepage分も計上
func (m *Manager) cgroupArgs(e *vmEntry) ([]string, error) {
	if m.opts.CgroupParent == "" {
		return nil, nil
	}
	shape := e.vm.Shape
	if shape.VCPUs == 0 {
		return nil, fmt.Errorf("vm %s has no shape for cgroup limits", e.vm.ID)
	}
	return []string{
		"--parent-cgroup", m.opts.CgroupParent,
		"--cgroup", "cpu.max=" + strconv.Itoa(shape.VCPUs*cpuPeriod) + " " + strconv.Itoa(cpuPeriod),
		"--cgroup", "memory.high=" + strconv.Itoa((shape.MemoryMiB+memoryHighOverheadMiB)<<20),
		"--cgroup", "memory.max=" + strconv.Itoa((shape.MemoryMiB+memoryMaxOverheadMiB)<<20),
		"--cgroup", "pids.max=" + strconv.Itoa(vmPidsMax),
	}, nil
}
