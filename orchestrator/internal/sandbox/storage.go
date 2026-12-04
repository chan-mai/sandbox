package sandbox

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// _IOW(0x94, 9, int)
const ficlone = 0x40049409

const hugePagesPool = "/sys/kernel/mm/hugepages/hugepages-2048kB/nr_hugepages"

func run(name string, args ...string) error {
	var stderr bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %v: %w: %s", name, args, err, bytes.TrimSpace(stderr.Bytes()))
	}
	return nil
}

func runInput(stdin string, name string, args ...string) error {
	var stderr bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %v: %w: %s", name, args, err, bytes.TrimSpace(stderr.Bytes()))
	}
	return nil
}

func createSubvolume(path string) error {
	return run("btrfs", "subvolume", "create", path)
}

func deleteSubvolume(path string) error {
	return run("btrfs", "subvolume", "delete", path)
}

// reflinkにNOCOW一致が必要, 配下の新規ファイルへ継承
func setNoCOW(dir string) error {
	return run("chattr", "+C", dir)
}

func reflink(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, out.Fd(), ficlone, in.Fd())
	if cerr := out.Close(); cerr != nil && errno == 0 {
		return cerr
	}
	if errno != 0 {
		os.Remove(dst)
		return fmt.Errorf("reflink %s to %s: %w", src, dst, errno)
	}
	return nil
}

func createVolume(path string, v Volume) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	err = f.Truncate(v.SizeMiB << 20)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	fsType := v.FSType
	if fsType == "" {
		fsType = "ext4"
	}
	args := []string{"-q"}
	if fsType == "ext4" {
		args = append(args, "-F")
	}
	if v.Label != nil {
		args = append(args, "-L", *v.Label)
	}
	args = append(args, v.MkfsExtraArgs...)
	args = append(args, path)
	return run("mkfs."+fsType, args...)
}

func processAlive(pid int, dir string) bool {
	if pid <= 0 {
		return false
	}
	comm, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil || string(bytes.TrimSpace(comm)) != "firecracker" {
		return false
	}
	// PID再利用時の誤判定防止, jailerは--id付与
	cmdline, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err == nil && bytes.Contains(cmdline, []byte("\x00--id\x00"+filepath.Base(dir)+"\x00")) {
		return true
	}
	// jailer導入前に起動したVM
	cwd, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
	return err == nil && cwd == dir
}

func hugePagesTotal() (int, error) {
	data, err := os.ReadFile(hugePagesPool)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(string(bytes.TrimSpace(data)))
}
