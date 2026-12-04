package uffd

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// linux/userfaultfd.h
const (
	ioctlCopy      = 0xc028aa03
	ioctlWake      = 0x8010aa02
	eventPagefault = 0x12
	eventRemove    = 0x15
	msgSize        = 32
)

const (
	prefetchChunkSize = 8 << 20
	hugePageSize      = 2 << 20
	madvPopulateRead  = 22
)

// Firecrackerのhandshake形式
type Mapping struct {
	BaseHostVirtAddr uint64 `json:"base_host_virt_addr"`
	Size             uint64 `json:"size"`
	Offset           uint64 `json:"offset"`
	PageSize         uint64 `json:"page_size"`
}

type uffdioCopy struct {
	Dst, Src, Len, Mode uint64
	Copy                int64
}

type uffdioRange struct {
	Start, Len uint64
}

var errVMGone = errors.New("guest memory is no longer mapped")

type Options struct {
	AcceptTimeout time.Duration
	// テスト用
	OnPrefetchDone func()
}

func Serve(ctx context.Context, ln *net.UnixListener, memPath string, log *slog.Logger, opts Options) error {
	if opts.AcceptTimeout > 0 {
		ln.SetDeadline(time.Now().Add(opts.AcceptTimeout))
	}
	conn, err := ln.AcceptUnix()
	ln.Close()
	if err != nil {
		return fmt.Errorf("accept firecracker connection: %w", err)
	}
	defer conn.Close()

	mappings, uffd, err := receiveHandshake(conn)
	if err != nil {
		return err
	}
	defer uffd.Close()
	peer := peerPID(conn)

	h, err := newHandler(uffd, memPath, mappings, log)
	if err != nil {
		killPeer(peer, log)
		return err
	}
	defer h.close()
	log.Info("uffd handshake", "firecracker_pid", peer, "regions", len(mappings), "page_size", mappings[0].PageSize, "bytes", h.total)

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// Firecracker終了時に接続がEOF
	go func() {
		io.Copy(io.Discard, conn)
		cancel(nil)
	}()
	go func() {
		<-ctx.Done()
		uffd.Close()
	}()
	go func() {
		if err := h.prefetch(ctx); err != nil {
			cancel(err)
			return
		}
		if opts.OnPrefetchDone != nil {
			opts.OnPrefetchDone()
		}
	}()

	err = h.serveFaults(ctx)
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		err = cause
	}
	if err != nil && !errors.Is(err, errVMGone) {
		killPeer(peer, log)
		return err
	}
	log.Info("firecracker disconnected", "faults", h.faults.Load())
	return nil
}

func receiveHandshake(conn *net.UnixConn) ([]Mapping, *os.File, error) {
	buf := make([]byte, 64<<10)
	oob := make([]byte, syscall.CmsgSpace(4))
	n, oobn, _, _, err := conn.ReadMsgUnix(buf, oob)
	if err != nil {
		return nil, nil, fmt.Errorf("read handshake: %w", err)
	}
	msgs, err := syscall.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return nil, nil, fmt.Errorf("parse handshake control message: %w", err)
	}
	var fds []int
	for _, m := range msgs {
		rights, err := syscall.ParseUnixRights(&m)
		if err == nil {
			fds = append(fds, rights...)
		}
	}
	if len(fds) != 1 {
		for _, fd := range fds {
			syscall.Close(fd)
		}
		return nil, nil, fmt.Errorf("handshake: expected 1 file descriptor, got %d", len(fds))
	}
	uffd := os.NewFile(uintptr(fds[0]), "userfaultfd")
	var mappings []Mapping
	if err := json.Unmarshal(buf[:n], &mappings); err != nil {
		uffd.Close()
		return nil, nil, fmt.Errorf("parse handshake mappings: %w", err)
	}
	if len(mappings) == 0 {
		uffd.Close()
		return nil, nil, errors.New("handshake: no memory regions")
	}
	return mappings, uffd, nil
}

func peerPID(conn *net.UnixConn) int {
	rc, err := conn.SyscallConn()
	if err != nil {
		return 0
	}
	var cred *syscall.Ucred
	rc.Control(func(fd uintptr) {
		cred, _ = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if cred == nil {
		return 0
	}
	return int(cred.Pid)
}

// ハンドラ異常時のゲスト無応答化防止
func killPeer(pid int, log *slog.Logger) {
	if pid <= 0 {
		return
	}
	log.Error("killing firecracker after uffd handler failure", "pid", pid)
	syscall.Kill(pid, syscall.SIGKILL)
}

type handler struct {
	uffd     *os.File
	rc       syscall.RawConn
	mem      []byte
	mappings []Mapping
	total    uint64
	log      *slog.Logger
	zero     []byte
	faults   atomic.Uint64

	mu      sync.Mutex
	removed []uffdioRange
}

func newHandler(uffd *os.File, memPath string, mappings []Mapping, log *slog.Logger) (*handler, error) {
	f, err := os.Open(memPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := uint64(fi.Size())
	var total uint64
	for _, m := range mappings {
		if err := m.validate(size); err != nil {
			return nil, err
		}
		total += m.Size
	}
	mem, err := syscall.Mmap(int(f.Fd()), 0, int(size), syscall.PROT_READ, syscall.MAP_PRIVATE)
	if err != nil {
		return nil, fmt.Errorf("mmap %s: %w", memPath, err)
	}
	rc, err := uffd.SyscallConn()
	if err != nil {
		syscall.Munmap(mem)
		return nil, err
	}
	return &handler{
		uffd:     uffd,
		rc:       rc,
		mem:      mem,
		mappings: mappings,
		total:    total,
		log:      log,
		zero:     make([]byte, mappings[0].PageSize),
	}, nil
}

func (m Mapping) validate(fileSize uint64) error {
	ps := m.PageSize
	if ps != uint64(os.Getpagesize()) && ps != hugePageSize {
		return fmt.Errorf("unsupported page size %d", ps)
	}
	if m.Size == 0 || m.BaseHostVirtAddr%ps != 0 || m.Size%ps != 0 || m.Offset%uint64(os.Getpagesize()) != 0 {
		return fmt.Errorf("misaligned region %#x+%#x for page size %d", m.BaseHostVirtAddr, m.Size, ps)
	}
	if m.Offset > fileSize || m.Size > fileSize-m.Offset {
		return fmt.Errorf("region %#x+%#x exceeds memory file size %d", m.Offset, m.Size, fileSize)
	}
	return nil
}

func (h *handler) close() {
	syscall.Munmap(h.mem)
}

func (h *handler) ioctl(req uintptr, arg unsafe.Pointer) syscall.Errno {
	var errno syscall.Errno
	err := h.rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	})
	if err != nil {
		return syscall.EBADF
	}
	return errno
}

func (h *handler) mapping(addr uint64) (Mapping, bool) {
	for _, m := range h.mappings {
		if addr >= m.BaseHostVirtAddr && addr-m.BaseHostVirtAddr < m.Size {
			return m, true
		}
	}
	return Mapping{}, false
}

// 転送元PTE未確立時のカーネル一時hugepage確保回避
func (h *handler) src(m Mapping, dst, length uint64) uint64 {
	off := m.Offset + dst - m.BaseHostVirtAddr
	syscall.Madvise(h.mem[off:off+length], madvPopulateRead)
	return uint64(uintptr(unsafe.Pointer(&h.mem[off])))
}

// 既存ページは1ページずつ読み飛ばし
func (h *handler) fill(m Mapping, dst, length uint64, zero bool) error {
	for length > 0 {
		c := uffdioCopy{Dst: dst, Len: length}
		if zero {
			c.Src = uint64(uintptr(unsafe.Pointer(&h.zero[0])))
			c.Len = m.PageSize
		} else {
			c.Src = h.src(m, dst, length)
		}
		errno := h.ioctl(ioctlCopy, unsafe.Pointer(&c))
		var step uint64
		switch {
		case errno == 0:
			step = c.Len
		case c.Copy > 0:
			step = uint64(c.Copy)
		case errno == syscall.EEXIST:
			step = m.PageSize
		case errno == syscall.EAGAIN:
			// 未読のremoveイベント処理待ち
			time.Sleep(time.Millisecond)
			continue
		case errno == syscall.ESRCH || errno == syscall.ENOENT || errno == syscall.EBADF:
			return errVMGone
		default:
			return fmt.Errorf("UFFDIO_COPY dst=%#x len=%#x: %w", dst, c.Len, errno)
		}
		dst += step
		length -= step
	}
	return nil
}

func (h *handler) isRemoved(addr uint64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.removed {
		if addr >= r.Start && addr-r.Start < r.Len {
			return true
		}
	}
	return false
}

func (h *handler) hasRemoved() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.removed) > 0
}

func (h *handler) prefetch(ctx context.Context) error {
	start := time.Now()
	for _, m := range h.mappings {
		chunk := max(prefetchChunkSize/m.PageSize, 1) * m.PageSize
		for off := uint64(0); off < m.Size; off += chunk {
			if ctx.Err() != nil {
				return nil
			}
			// balloonで解放済み範囲へのファイル内容書き戻し防止
			if h.hasRemoved() {
				h.log.Warn("prefetch stopped after remove event")
				return nil
			}
			if err := h.fill(m, m.BaseHostVirtAddr+off, min(chunk, m.Size-off), false); err != nil {
				if errors.Is(err, errVMGone) {
					return nil
				}
				return fmt.Errorf("prefetch: %w", err)
			}
		}
	}
	h.log.Info("prefetch done", "bytes", h.total, "elapsed", time.Since(start), "faults", h.faults.Load())
	return nil
}

func (h *handler) serveFaults(ctx context.Context) error {
	buf := make([]byte, msgSize*64)
	for {
		n, err := h.uffd.Read(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, os.ErrClosed) {
				return nil
			}
			return fmt.Errorf("read uffd event: %w", err)
		}
		for off := 0; off+msgSize <= n; off += msgSize {
			if err := h.handle(buf[off : off+msgSize]); err != nil {
				return err
			}
		}
	}
}

func (h *handler) handle(msg []byte) error {
	a := binary.NativeEndian.Uint64(msg[8:16])
	b := binary.NativeEndian.Uint64(msg[16:24])
	switch msg[0] {
	case eventPagefault:
		h.faults.Add(1)
		m, ok := h.mapping(b)
		if !ok {
			return fmt.Errorf("page fault outside guest memory: %#x", b)
		}
		page := b &^ (m.PageSize - 1)
		removed := h.isRemoved(page)
		c := uffdioCopy{Dst: page, Len: m.PageSize}
		if removed {
			c.Src = uint64(uintptr(unsafe.Pointer(&h.zero[0])))
		} else {
			c.Src = h.src(m, page, m.PageSize)
		}
		switch errno := h.ioctl(ioctlCopy, unsafe.Pointer(&c)); errno {
		case 0:
		case syscall.EEXIST:
			// 先読みで転送済み, 待機スレッド再開のみ
			r := uffdioRange{Start: page, Len: m.PageSize}
			if errno := h.ioctl(ioctlWake, unsafe.Pointer(&r)); errno != 0 && errno != syscall.ESRCH {
				return fmt.Errorf("UFFDIO_WAKE %#x: %w", page, errno)
			}
		case syscall.EAGAIN:
			return h.fill(m, page, m.PageSize, removed)
		case syscall.ESRCH, syscall.ENOENT:
			return errVMGone
		default:
			return fmt.Errorf("UFFDIO_COPY fault %#x: %w", page, errno)
		}
	case eventRemove:
		h.mu.Lock()
		h.removed = append(h.removed, uffdioRange{Start: a, Len: b - a})
		h.mu.Unlock()
	default:
		h.log.Warn("ignoring unexpected uffd event", "event", msg[0])
	}
	return nil
}
