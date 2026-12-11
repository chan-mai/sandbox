package sandbox

import (
	"fmt"
	"syscall"
)

func diskUsage(path string) (size, free int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	return int64(st.Blocks) * st.Bsize, int64(st.Bavail) * st.Bsize, nil
}

// 書込み後もMinFreeDisk以上残る場合のみ許可
func (m *Manager) checkDisk(need int64) error {
	if m.opts.MinFreeDisk <= 0 {
		return nil
	}
	_, free, err := diskUsage(m.root)
	if err != nil {
		return err
	}
	if free-need < m.opts.MinFreeDisk {
		return fmt.Errorf("state dir has %d MiB free, needs %d MiB plus %d MiB reserve: %w",
			free>>20, need>>20, m.opts.MinFreeDisk>>20, ErrNoCapacity)
	}
	return nil
}
