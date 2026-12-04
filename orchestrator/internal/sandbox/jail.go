package sandbox

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	JailExecCommand = "jail-exec"
	jailUIDRange    = 1 << 16
	restoreState    = "restore.vmstate"
	snapshotTmpDir  = "snapshot.tmp"
	// jailer規約: <exec名>.pid
	jailPIDFile = "firecracker.pid"
)

func (m *Manager) jailBase() string { return filepath.Join(m.root, "jail") }

// jailer規約: <base>/<exec名>/<id>/root
func (m *Manager) jailRoot(id string) string {
	return filepath.Join(m.jailBase(), "firecracker", id, "root")
}

// 呼び出し側でe.mu取得済み
func (m *Manager) allocUID(e *vmEntry) error {
	if e.vm.UID != 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	used := map[int]bool{}
	for _, o := range m.vms {
		used[o.vm.UID] = true
	}
	for i := range jailUIDRange {
		if uid := m.opts.JailUIDBase + i; !used[uid] {
			e.vm.UID = uid
			return nil
		}
	}
	return fmt.Errorf("no free jail uid: %w", ErrNoCapacity)
}

func (m *Manager) chownJail(e *vmEntry, gen *generation) error {
	uid := e.vm.UID
	paths := []string{e.dir}
	for _, v := range gen.img.Volumes {
		paths = append(paths, filepath.Join(e.dir, v.Image))
	}
	for _, p := range paths {
		if err := os.Chown(p, uid, uid); err != nil {
			return err
		}
	}
	return os.Chmod(e.dir, 0o700)
}

// 既存分は削除して再作成
func (m *Manager) jailWritableDir(e *vmEntry, dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	return os.Chown(dir, e.vm.UID, e.vm.UID)
}

// 前回起動時のjailer生成物, 再作成時のEEXIST回避
func clearJailArtifacts(dir string) error {
	for _, name := range []string{"dev", "sys", "run", "firecracker", jailPIDFile} {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

// jailerはfork後に終了, firecrackerは新PID namespaceのPID 1
func (m *Manager) jailArgs(e *vmEntry, gen *generation, fcArgs []string) ([]string, error) {
	cg, err := m.cgroupArgs(e)
	if err != nil {
		return nil, err
	}
	args := []string{JailExecCommand, "-src", e.dir, "-root", m.jailRoot(e.vm.ID)}
	for _, p := range gen.img.JailPaths {
		args = append(args, "-bind", p)
	}
	jailer := filepath.Join(filepath.Dir(gen.img.Firecracker), "jailer")
	args = append(args, "--", jailer,
		"--id", e.vm.ID,
		"--exec-file", gen.img.Firecracker,
		"--uid", strconv.Itoa(e.vm.UID),
		"--gid", strconv.Itoa(e.vm.UID),
		"--chroot-base-dir", m.jailBase(),
		"--cgroup-version", "2",
		"--new-pid-ns",
	)
	args = append(args, cg...)
	if gen.img.Network != nil {
		args = append(args, "--netns", filepath.Join("/run/netns", netnsName(e.vm.ID)))
	}
	return append(append(args, "--"), fcArgs...), nil
}

// jailer終了後にchroot内へ書出されたfirecrackerのホスト側PID
func waitJailer(ctx context.Context, cmd *exec.Cmd, dir string) (int, error) {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return 0, fmt.Errorf("jailer failed: %w", err)
		}
	case <-ctx.Done():
		cmd.Process.Kill()
		return 0, fmt.Errorf("jailer did not exit: %w", ctx.Err())
	}
	raw, err := os.ReadFile(filepath.Join(dir, jailPIDFile))
	if err != nil {
		return 0, fmt.Errorf("read firecracker pid: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid firecracker pid %q", raw)
	}
	return pid, nil
}

// ゾンビは終了扱い
func pidRunning(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	i := bytes.LastIndexByte(stat, ')')
	return i >= 0 && i+2 < len(stat) && stat[i+2] != 'Z'
}

type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

// 専用mount namespace内で実行, firecracker終了時にマウント消滅
func RunJailExec(args []string) error {
	fs := flag.NewFlagSet(JailExecCommand, flag.ContinueOnError)
	src := fs.String("src", "", "vm directory used as the chroot root")
	root := fs.String("root", "", "chroot root path expected by jailer")
	var binds stringList
	fs.Var(&binds, "bind", "nix store path bind mounted read-only at the same path in the chroot")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cmd := fs.Args()
	if *src == "" || *root == "" || len(cmd) == 0 {
		return errors.New("usage: jail-exec -src DIR -root DIR [-bind PATH]... -- JAILER ARGS...")
	}
	if err := os.MkdirAll(*root, 0o700); err != nil {
		return err
	}
	if err := syscall.Mount(*src, *root, "", syscall.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind %s: %w", *src, err)
	}
	for _, p := range binds {
		if !strings.HasPrefix(p, nixStoreDir) || filepath.Clean(p) != p {
			return fmt.Errorf("bind path %q is not a nix store path", p)
		}
		if err := bindReadOnly(p, filepath.Join(*root, p)); err != nil {
			return err
		}
	}
	return syscall.Exec(cmd[0], cmd, os.Environ())
}

func bindReadOnly(src, dst string) error {
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if st.IsDir() {
		err = os.Mkdir(dst, 0o755)
	} else {
		var f *os.File
		if f, err = os.OpenFile(dst, os.O_CREATE|os.O_EXCL, 0o444); err == nil {
			f.Close()
		}
	}
	if err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := syscall.Mount(src, dst, "", syscall.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind %s: %w", src, err)
	}
	// MS_RDONLYはbind作成時に無視, remount必須
	if err := syscall.Mount("", dst, "", syscall.MS_BIND|syscall.MS_REMOUNT|syscall.MS_RDONLY, ""); err != nil {
		return fmt.Errorf("remount %s read-only: %w", dst, err)
	}
	return nil
}
