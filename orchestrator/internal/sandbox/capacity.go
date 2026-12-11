package sandbox

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
)

const hugePageMiB = 2

type Capacity struct {
	VCPUs int `json:"vcpus"`
	// 作成済みVMのvCPU数合計
	VCPUsAllocated int `json:"vcpus_allocated"`
	MemoryMiB      int `json:"memory_mib"`
	// hugepage利用時はプール残量
	MemoryFreeMiB int     `json:"memory_free_mib"`
	Shapes        []Shape `json:"shapes"`
	VMs           int     `json:"vms"`
	Snapshots     int     `json:"snapshots"`
	// 状態ディレクトリのファイルシステム
	DiskBytes     int64 `json:"disk_bytes"`
	DiskFreeBytes int64 `json:"disk_free_bytes"`
}

func (m *Manager) Capacity() Capacity {
	c := Capacity{VCPUs: runtime.NumCPU(), Shapes: m.allowedShapes()}
	m.mu.Lock()
	hugeUsed := 0
	for _, n := range m.hugeUsed {
		hugeUsed += n
	}
	for _, e := range m.vms {
		if !e.vm.BaseBuilder {
			c.VMs++
			c.VCPUsAllocated += e.vm.Shape.VCPUs
		}
	}
	m.mu.Unlock()
	m.snapMu.RLock()
	c.Snapshots = len(m.snaps)
	m.snapMu.RUnlock()
	c.DiskBytes, c.DiskFreeBytes, _ = diskUsage(m.root)
	total, err := hugePagesTotal()
	if err == nil && total > 0 && m.opts.HugePages != "None" && m.opts.HugePages != "Transparent" {
		c.MemoryMiB = total * hugePageMiB
		c.MemoryFreeMiB = max(total-hugeUsed, 0) * hugePageMiB
		return c
	}
	c.MemoryMiB, c.MemoryFreeMiB = memInfo()
	return c
}

func memInfo() (total, avail int) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		kib, _ := strconv.Atoi(fields[1])
		switch fields[0] {
		case "MemTotal:":
			total = kib >> 10
		case "MemAvailable:":
			avail = kib >> 10
		}
	}
	return total, avail
}
