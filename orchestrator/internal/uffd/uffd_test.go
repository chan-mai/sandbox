package uffd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

const (
	ioctlAPI         = 0xc018aa3f
	ioctlRegister    = 0xc020aa00
	uffdAPI          = 0xaa
	registerMissing  = 1
	userModeOnlyFlag = 1
)

type uffdioAPI struct {
	API, Features, Ioctls uint64
}

type uffdioRegister struct {
	Range  uffdioRange
	Mode   uint64
	Ioctls uint64
}

func rawIoctl(fd int, req uintptr, arg unsafe.Pointer) syscall.Errno {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(arg))
	return errno
}

// Firecrackerのuffd作成, 登録を模倣
func registeredMemory(t *testing.T, size int) (int, []byte) {
	t.Helper()
	r, _, errno := syscall.Syscall(sysUserfaultfd, syscall.O_CLOEXEC|syscall.O_NONBLOCK|userModeOnlyFlag, 0, 0)
	if errno != 0 {
		t.Skipf("userfaultfd unavailable: %v", errno)
	}
	fd := int(r)
	t.Cleanup(func() { syscall.Close(fd) })
	api := uffdioAPI{API: uffdAPI}
	if errno := rawIoctl(fd, ioctlAPI, unsafe.Pointer(&api)); errno != 0 {
		t.Fatalf("UFFDIO_API: %v", errno)
	}
	mem, err := syscall.Mmap(-1, 0, size, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANONYMOUS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Munmap(mem) })
	reg := uffdioRegister{
		Range: uffdioRange{Start: uint64(uintptr(unsafe.Pointer(&mem[0]))), Len: uint64(size)},
		Mode:  registerMissing,
	}
	if errno := rawIoctl(fd, ioctlRegister, unsafe.Pointer(&reg)); errno != 0 {
		t.Fatalf("UFFDIO_REGISTER: %v", errno)
	}
	return fd, mem
}

func TestServeCopiesMemoryFile(t *testing.T) {
	// フォルト中スレッドのP占有, GC停止待ち回避
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(max(4, runtime.GOMAXPROCS(0))))
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	page := os.Getpagesize()
	size := 3*prefetchChunkSize + 5*page
	offset := page
	content := make([]byte, offset+size)
	rand.Read(content)
	dir := t.TempDir()
	memPath := filepath.Join(dir, "memory")
	if err := os.WriteFile(memPath, content, 0o600); err != nil {
		t.Fatal(err)
	}

	memFile, err := os.Open(memPath)
	if err != nil {
		t.Fatal(err)
	}
	fd, mem := registeredMemory(t, size)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "uffd.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	served := make(chan error, 1)
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	go func() {
		served <- Serve(context.Background(), ln, memFile, log, Options{
			AcceptTimeout:  5 * time.Second,
			OnPrefetchDone: func() { close(done) },
		})
	}()

	conn, err := net.DialUnix("unix", nil, ln.Addr().(*net.UnixAddr))
	if err != nil {
		t.Fatal(err)
	}
	msg, _ := json.Marshal([]Mapping{{
		BaseHostVirtAddr: uint64(uintptr(unsafe.Pointer(&mem[0]))),
		Size:             uint64(size),
		Offset:           uint64(offset),
		PageSize:         uint64(page),
	}})
	if _, _, err := conn.WriteMsgUnix(msg, syscall.UnixRights(fd), nil); err != nil {
		t.Fatal(err)
	}

	// 先読みと並行のフォルト処理確認
	for _, off := range []int{size - page, 2 * prefetchChunkSize, 0} {
		if !bytes.Equal(mem[off:off+page], content[offset+off:offset+off+page]) {
			t.Fatalf("page at %#x differs from memory file", off)
		}
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("prefetch did not finish")
	}
	if !bytes.Equal(mem, content[offset:]) {
		t.Fatal("guest memory differs from memory file")
	}

	conn.Close()
	select {
	case err := <-served:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after disconnect")
	}
}

func TestMappingValidate(t *testing.T) {
	page := uint64(os.Getpagesize())
	cases := []struct {
		name     string
		m        Mapping
		fileSize uint64
		ok       bool
	}{
		{"base page", Mapping{BaseHostVirtAddr: page, Size: 4 * page, PageSize: page}, 4 * page, true},
		{"huge page", Mapping{BaseHostVirtAddr: hugePageSize, Size: hugePageSize, PageSize: hugePageSize}, hugePageSize, true},
		{"unsupported page size", Mapping{Size: 2 * page, PageSize: 2 * page}, 4 * page, false},
		{"misaligned base", Mapping{BaseHostVirtAddr: page / 2, Size: page, PageSize: page}, 4 * page, false},
		{"empty", Mapping{PageSize: page}, 4 * page, false},
		{"beyond file", Mapping{Size: page, Offset: 4 * page, PageSize: page}, 4 * page, false},
		{"misaligned offset", Mapping{Size: page, Offset: 1, PageSize: page}, 4 * page, false},
	}
	for _, c := range cases {
		if err := c.m.validate(c.fileSize); (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}
