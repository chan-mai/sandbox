package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/chan-mai/sandbox/orchestrator/internal/egress"
	"github.com/chan-mai/sandbox/orchestrator/internal/firecracker"
)

var (
	ErrNotFound   = errors.New("not found")
	ErrConflict   = errors.New("conflict")
	ErrNoCapacity = errors.New("insufficient host capacity")
	ErrInvalid    = errors.New("invalid request")
)

// orchestrator自身を再実行するサブコマンド
const UffdHandlerCommand = "uffd-handler"

type State string

const (
	StateRunning State = "running"
	StatePaused  State = "paused"
	StateStopped State = "stopped"
	// メモリ状態を保存して停止
	StateHibernated State = "hibernated"
	StateUnknown    State = "unknown"
)

const (
	apiSocket      = "api.sock"
	vsockSocket    = "notify.vsock"
	configFile     = "config.json"
	vmFile         = "vm.json"
	snapshotFile   = "snapshot.json"
	consoleLog     = "console.log"
	uffdSocket     = "uffd.sock"
	uffdLog        = "uffd.log"
	vmStateFile    = "vmstate"
	memoryFile     = "memory"
	hibernateDir   = "hibernate"
	apiWaitTimeout = 10 * time.Second
	// sync, poweroff要求から電源断までの上限
	shutdownTimeout = 30 * time.Second
)

type VM struct {
	ID         string    `json:"id"`
	Name       string    `json:"name,omitempty"`
	Owner      string    `json:"owner,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	SnapshotID string    `json:"snapshot_id,omitempty"`
	PID        int       `json:"pid,omitempty"`
	NetIndex   int       `json:"net_index,omitempty"`
	UID        int       `json:"uid,omitempty"`
	Image      ImageInfo `json:"image"`
	Shape      Shape     `json:"shape"`
	// 秒, nil時はorchestratorの既定値
	IdleTimeout *int `json:"idle_timeout,omitempty"`
	// ベーススナップショット作成用, API非公開
	BaseBuilder bool `json:"base_builder,omitempty"`
	// VM単位の環境変数のキー, 値はゲスト内のみ保持
	EnvKeys []string `json:"env_keys,omitempty"`
	// 停止, 休止の検出時刻, 起動時に消去
	InactiveSince *time.Time `json:"inactive_since,omitempty"`
}

type VMStatus struct {
	VM
	State    State  `json:"state"`
	VsockUDS string `json:"vsock_uds"`
	Ready    *bool  `json:"ready,omitempty"`
	// アイドル判定の条件に最後に該当した時刻
	LastActiveAt *time.Time `json:"last_active_at,omitempty"`
}

type Snapshot struct {
	ID        string    `json:"id"`
	VMID      string    `json:"vm_id"`
	Owner     string    `json:"owner,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Image     ImageInfo `json:"image"`
	Shape     Shape     `json:"shape"`
	// 最後に復帰元となった時刻
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

type vmEntry struct {
	mu  sync.Mutex
	vm  VM
	dir string
	// discard後, 待機中の操作による再作成防止
	deleted bool
}

func (e *vmEntry) hibernatePath() string { return filepath.Join(e.dir, hibernateDir) }

// rename完了後のみvmstate存在
func (e *vmEntry) hibernated() bool {
	_, err := os.Stat(filepath.Join(e.hibernatePath(), vmStateFile))
	return err == nil
}

type Options struct {
	// 新規VMのmachine-config.huge_pages, 空はimage.jsonの値
	HugePages string
	// 新規VMをベーススナップショットから復帰
	Base bool
	// 0で自動休止無効
	IdleHibernate time.Duration
	// 停止, 休止中VMと未使用スナップショットの保持期間, 0で無効
	DeleteUnused time.Duration
	// 状態ディレクトリに残す空き容量, 0で確認無効
	MinFreeDisk int64
	// VMごとにここから一意のuid/gid割当
	JailUIDBase int
	// イメージ既定値以外に作成を許可するvCPU数, メモリ量
	Shapes []Shape
	// /sys/fs/cgroup直下の親cgroup名, 空で資源制限無効
	CgroupParent string
	// nilでegress制御無効
	Egress *egress.Controller
}

type Manager struct {
	// 新規VM用の現行世代
	img     *Image
	current *generation
	root    string
	log     *slog.Logger
	opts    Options
	exe     string

	mu       sync.Mutex
	vms      map[string]*vmEntry
	hugeUsed map[string]int

	snapMu sync.RWMutex
	snaps  map[string]*Snapshot

	// キーはShape.String()
	baseMu       sync.Mutex
	bases        map[string]string
	baseBuilding map[string]bool

	actMu    sync.Mutex
	activity map[string]*activity

	genMu sync.Mutex
	gens  map[string]*generation
}

// ゲストのvsockポート
const (
	CDPPort     = 9222
	DesktopPort = 8080
	ClockPort   = 10000
	AgentPort   = 10001
)

var idPattern = regexp.MustCompile(`^(vm|snap)-[0-9a-f]{8}$`)

func validID(prefix, id string) bool {
	m := idPattern.FindStringSubmatch(id)
	return m != nil && m[1] == prefix
}

func newID(prefix string) string {
	b := make([]byte, 4)
	rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

func NewManager(ctx context.Context, imageSource string, root string, log *slog.Logger, opts Options) (*Manager, error) {
	if opts.JailUIDBase <= 0 {
		return nil, fmt.Errorf("invalid jail uid base %d", opts.JailUIDBase)
	}
	switch opts.HugePages {
	case "", "None", "Transparent", "2M":
	default:
		return nil, fmt.Errorf("unsupported huge pages mode %q", opts.HugePages)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	m := &Manager{
		root:     root,
		log:      log,
		opts:     opts,
		exe:      exe,
		vms:      map[string]*vmEntry{},
		hugeUsed: map[string]int{},
		snaps:    map[string]*Snapshot{},
		activity: map[string]*activity{},
		gens:     map[string]*generation{},
		bases:    map[string]string{},

		baseBuilding: map[string]bool{},
	}
	for _, d := range []string{m.vmsDir(), m.snapsDir()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	if err := setNoCOW(m.snapsDir()); err != nil {
		return nil, err
	}
	if err := m.loadGenerations(ctx, imageSource); err != nil {
		return nil, err
	}
	if err := m.setupCgroupParent(); err != nil {
		return nil, fmt.Errorf("setup cgroup: %w", err)
	}
	if m.img.Network != nil {
		if err := setupHostNetwork(); err != nil {
			return nil, fmt.Errorf("setup host network: %w", err)
		}
	}
	if err := m.load(); err != nil {
		return nil, err
	}
	// netns, cgroupの削除前に終了
	m.killStrayProcesses(jailedProcesses())
	m.pruneNetns()
	m.updateNetworks()
	if opts.Egress != nil {
		opts.Egress.OnRootChange(m.rebuildBases)
	}
	m.pruneImages()
	m.pruneCgroups()
	if err := m.initBase(); err != nil {
		return nil, err
	}
	if _, err := configShape(m.img.Config); err != nil {
		return nil, fmt.Errorf("image: %w", err)
	}
	// 既定値以外は初回使用時に作成
	m.ensureBase(m.allowedShapes()[0])
	go m.idleLoop()
	go m.housekeepLoop()
	return m, nil
}

func (m *Manager) vmsDir() string   { return filepath.Join(m.root, "vms") }
func (m *Manager) snapsDir() string { return filepath.Join(m.root, "snapshots") }

func (m *Manager) load() error {
	entries, err := os.ReadDir(m.vmsDir())
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if !validID("vm", ent.Name()) {
			continue
		}
		dir := filepath.Join(m.vmsDir(), ent.Name())
		var vm VM
		if err := readJSON(filepath.Join(dir, vmFile), &vm); err != nil {
			// subvolume作成直後, vm.json書込み前の異常終了
			if errors.Is(err, os.ErrNotExist) {
				m.log.Info("removing vm directory without vm.json", "dir", dir)
				if err := deleteSubvolume(dir); err != nil {
					m.log.Error("delete vm directory", "dir", dir, "err", err)
				}
				continue
			}
			m.log.Warn("skip vm directory", "dir", dir, "err", err)
			continue
		}
		if vm.Image.ID == "" {
			m.log.Warn("vm has no image generation, assigning current", "vm", vm.ID)
			vm.Image = m.current.info
			if err := writeJSON(filepath.Join(dir, vmFile), vm); err != nil {
				return err
			}
		}
		if vm.Shape == (Shape{}) {
			if raw, err := os.ReadFile(filepath.Join(dir, configFile)); err == nil {
				if s, err := configShape(raw); err == nil {
					vm.Shape = s
					if err := writeJSON(filepath.Join(dir, vmFile), vm); err != nil {
						return err
					}
				}
			}
		}
		e := &vmEntry{vm: vm, dir: dir}
		m.vms[vm.ID] = e
		if err := m.recoverHibernation(e); err != nil {
			return err
		}
		if processAlive(vm.PID, dir) {
			if err := m.reserveHugePages(e, false); err != nil {
				m.log.Warn("read hugepage usage", "vm", vm.ID, "err", err)
			}
		}
	}
	entries, err = os.ReadDir(m.snapsDir())
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if !validID("snap", ent.Name()) {
			continue
		}
		var s Snapshot
		p := filepath.Join(m.snapsDir(), ent.Name(), snapshotFile)
		if err := readJSON(p, &s); err != nil {
			m.log.Warn("skip snapshot directory", "name", ent.Name(), "err", err)
			continue
		}
		if s.Image.ID == "" {
			m.log.Warn("snapshot has no image generation, assigning current", "snapshot", s.ID)
			s.Image = m.current.info
			if err := writeJSON(p, s); err != nil {
				return err
			}
		}
		if s.Shape == (Shape{}) {
			if raw, err := os.ReadFile(filepath.Join(m.snapsDir(), ent.Name(), configFile)); err == nil {
				if sh, err := configShape(raw); err == nil {
					s.Shape = sh
					if err := writeJSON(p, s); err != nil {
						return err
					}
				}
			}
		}
		m.snaps[s.ID] = &s
	}
	m.log.Info("state loaded", "vms", len(m.vms), "snapshots", len(m.snaps))
	for _, e := range m.vms {
		if e.vm.BaseBuilder {
			m.log.Info("removing leftover base builder vm", "id", e.vm.ID)
			m.discard(e)
		}
	}
	return nil
}

func (m *Manager) entry(id string) (*vmEntry, error) {
	if !validID("vm", id) {
		return nil, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.vms[id]
	if !ok || e.vm.BaseBuilder {
		return nil, ErrNotFound
	}
	return e, nil
}

// 削除済みはErrNotFound, 呼び出し側でUnlock
func (m *Manager) lockEntry(id string) (*vmEntry, error) {
	e, err := m.entry(id)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.deleted {
		e.mu.Unlock()
		return nil, ErrNotFound
	}
	return e, nil
}

func (m *Manager) Create(ctx context.Context, o CreateOptions) (VMStatus, error) {
	shape, err := m.resolveShape(o)
	if err != nil {
		return VMStatus{}, err
	}
	if err := validateIdleTimeout(o.IdleTimeout); err != nil {
		return VMStatus{}, err
	}
	if err := ValidateName(o.Name); err != nil {
		return VMStatus{}, err
	}
	if o.ID != "" && !validID("vm", o.ID) {
		return VMStatus{}, fmt.Errorf("invalid vm id %q: %w", o.ID, ErrInvalid)
	}
	if err := ValidateEnv(envPointers(o.Env), false); err != nil {
		return VMStatus{}, err
	}
	nv := newVM{id: o.ID, image: m.current.info, shape: shape, idleTimeout: o.IdleTimeout, name: o.Name, owner: o.Owner, egress: o.Egress}
	m.baseMu.Lock()
	base := m.bases[shape.String()]
	m.baseMu.Unlock()
	if base != "" {
		st, err := m.restoreFrom(ctx, base, m.current, nv)
		if err != nil || len(o.Env) == 0 {
			return st, err
		}
		return m.finishEnv(ctx, st.ID, o.Env, false)
	}
	m.ensureBase(shape)
	e, err := m.coldCreate(ctx, nv)
	if err != nil {
		return VMStatus{}, err
	}
	m.log.Info("vm created", "id", e.vm.ID, "pid", e.vm.PID)
	go m.ensureGuestCA(e.vm.ID)
	if len(o.Env) > 0 {
		return m.finishEnv(ctx, e.vm.ID, o.Env, false)
	}
	return m.status(ctx, e, false), nil
}

// 適用失敗時はVMを削除
func (m *Manager) finishEnv(ctx context.Context, id string, vars map[string]string, restored bool) (VMStatus, error) {
	if err := m.initEnv(ctx, id, vars, restored); err != nil {
		if derr := m.Delete(context.WithoutCancel(ctx), id); derr != nil {
			m.log.Error("delete vm after environment failure", "vm", id, "err", derr)
		}
		return VMStatus{}, err
	}
	return m.Get(ctx, id, false)
}

func (m *Manager) coldCreate(ctx context.Context, nv newVM) (*vmEntry, error) {
	e, err := m.newVMDir(nv)
	if err != nil {
		return nil, err
	}
	m.setEgress(e.vm.ID, nv.egress)
	err = func() error {
		for _, v := range m.img.Volumes {
			if err := createVolume(filepath.Join(e.dir, v.Image), v); err != nil {
				return err
			}
		}
		cfg, err := m.img.vmConfig(m.opts.HugePages, nv.shape)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(e.dir, configFile), cfg, 0o644)
	}()
	if err == nil {
		e.mu.Lock()
		err = m.reserveHugePages(e, true)
		if err == nil {
			err = m.setupNetwork(e)
		}
		if err == nil {
			err = m.launch(ctx, e, true)
		}
		e.mu.Unlock()
	}
	if err != nil {
		m.discard(e)
		return nil, err
	}
	return e, nil
}

// o.Shapeはスナップショットの値固定, 指定不可
func (m *Manager) Restore(ctx context.Context, snapID string, o CreateOptions) (VMStatus, error) {
	if !validID("snap", snapID) {
		return VMStatus{}, ErrNotFound
	}
	if o.Shape != nil {
		return VMStatus{}, fmt.Errorf("shape cannot be changed when restoring a snapshot: %w", ErrInvalid)
	}
	if err := validateIdleTimeout(o.IdleTimeout); err != nil {
		return VMStatus{}, err
	}
	if err := ValidateName(o.Name); err != nil {
		return VMStatus{}, err
	}
	if o.ID != "" && !validID("vm", o.ID) {
		return VMStatus{}, fmt.Errorf("invalid vm id %q: %w", o.ID, ErrInvalid)
	}
	if err := ValidateEnv(envPointers(o.Env), false); err != nil {
		return VMStatus{}, err
	}
	st, err := m.restoreSnapshot(ctx, snapID, o)
	if err != nil {
		return st, err
	}
	m.markSnapshotUsed(snapID, time.Now())
	go m.ensureGuestCA(st.ID)
	// スナップショット時点の環境変数を破棄
	return m.finishEnv(ctx, st.ID, o.Env, true)
}

func (m *Manager) restoreSnapshot(ctx context.Context, snapID string, o CreateOptions) (VMStatus, error) {
	m.snapMu.RLock()
	defer m.snapMu.RUnlock()
	snap, ok := m.snaps[snapID]
	if !ok {
		return VMStatus{}, ErrNotFound
	}
	gen, err := m.genOf(snap.Image)
	if err != nil {
		return VMStatus{}, err
	}
	nv := newVM{id: o.ID, snapID: snapID, image: snap.Image, shape: snap.Shape, idleTimeout: o.IdleTimeout, name: o.Name, owner: o.Owner, egress: o.Egress}
	return m.restoreFrom(ctx, filepath.Join(m.snapsDir(), snapID), gen, nv)
}

type newVM struct {
	// 空で生成
	id          string
	snapID      string
	baseBuilder bool
	image       ImageInfo
	shape       Shape
	idleTimeout *int
	name        string
	owner       string
	egress      *egress.Policy
}

func (m *Manager) restoreFrom(ctx context.Context, sdir string, gen *generation, nv newVM) (VMStatus, error) {
	start := time.Now()
	e, err := m.newVMDir(nv)
	if err != nil {
		return VMStatus{}, err
	}
	// 再開前に適用
	m.setEgress(e.vm.ID, nv.egress)
	err = func() error {
		// メモリ状態とディスク内容の一致維持
		for _, v := range gen.img.Volumes {
			if err := reflink(filepath.Join(sdir, v.Image), filepath.Join(e.dir, v.Image)); err != nil {
				return err
			}
		}
		if err := copyFile(filepath.Join(sdir, configFile), filepath.Join(e.dir, configFile)); err != nil {
			return err
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if err := m.resumeFrom(ctx, e, sdir); err != nil {
			return err
		}
		return m.client(e).Resume(ctx)
	}()
	if err != nil {
		m.discard(e)
		return VMStatus{}, err
	}
	m.syncGuestClock(ctx, e)
	m.log.Info("vm restored", "id", e.vm.ID, "from", sdir, "elapsed", time.Since(start))
	return m.status(ctx, e, false), nil
}

// 呼び出し側でe.mu取得済み, 一時停止状態で復帰
func (m *Manager) resumeFrom(ctx context.Context, e *vmEntry, sdir string) error {
	if err := m.reserveHugePages(e, true); err != nil {
		return err
	}
	if err := m.setupNetwork(e); err != nil {
		m.releaseHugePages(e.vm.ID)
		return err
	}
	if err := m.allocUID(e); err != nil {
		m.releaseHugePages(e.vm.ID)
		return err
	}
	// chroot外のvmstate読込不可
	if err := copyFile(filepath.Join(sdir, vmStateFile), filepath.Join(e.dir, restoreState)); err != nil {
		m.releaseHugePages(e.vm.ID)
		return err
	}
	defer os.Remove(filepath.Join(e.dir, restoreState))
	handler, err := m.startUffdHandler(e, filepath.Join(sdir, memoryFile))
	if err != nil {
		m.releaseHugePages(e.vm.ID)
		return err
	}
	err = m.launch(ctx, e, false)
	if err == nil {
		// chroot内の相対パス, ドライブ, vsockは上書き不要
		err = m.client(e).LoadSnapshot(ctx, firecracker.SnapshotLoadParams{
			SnapshotPath: restoreState,
			MemBackend: firecracker.MemoryBackend{
				BackendType: "Uffd",
				BackendPath: uffdSocket,
			},
		})
	}
	if err != nil {
		handler.Kill()
		m.kill(e)
	}
	return err
}

func (m *Manager) newVMDir(nv newVM) (*vmEntry, error) {
	if err := m.checkDisk(0); err != nil {
		return nil, err
	}
	id := nv.id
	if id == "" {
		id = newID("vm")
	}
	m.mu.Lock()
	_, exists := m.vms[id]
	m.mu.Unlock()
	if exists {
		return nil, fmt.Errorf("vm %s already exists: %w", id, ErrConflict)
	}
	dir := filepath.Join(m.vmsDir(), id)
	if err := createSubvolume(dir); err != nil {
		return nil, err
	}
	e := &vmEntry{vm: VM{
		ID:          id,
		Name:        nv.name,
		Owner:       nv.owner,
		CreatedAt:   time.Now().UTC(),
		SnapshotID:  nv.snapID,
		BaseBuilder: nv.baseBuilder,
		Image:       nv.image,
		Shape:       nv.shape,
		IdleTimeout: nv.idleTimeout,
	}, dir: dir}
	if err := setNoCOW(dir); err != nil {
		deleteSubvolume(dir)
		return nil, err
	}
	if err := writeJSON(filepath.Join(dir, vmFile), e.vm); err != nil {
		deleteSubvolume(dir)
		return nil, err
	}
	m.mu.Lock()
	m.vms[id] = e
	m.mu.Unlock()
	return e, nil
}

func (m *Manager) discard(e *vmEntry) {
	m.discardIf(e, nil)
}

// condはe.mu取得後に評価
func (m *Manager) discardIf(e *vmEntry, cond func() bool) bool {
	e.mu.Lock()
	if cond != nil && (e.deleted || !cond()) {
		e.mu.Unlock()
		return false
	}
	e.deleted = true
	m.kill(e)
	if m.opts.Egress != nil {
		m.opts.Egress.UnregisterVM(e.vm.ID)
	}
	m.teardownNetwork(e)
	m.removeCgroup(e.vm.ID)
	e.mu.Unlock()
	if err := os.RemoveAll(filepath.Dir(m.jailRoot(e.vm.ID))); err != nil {
		m.log.Error("delete jail directory", "vm", e.vm.ID, "err", err)
	}
	if err := deleteSubvolume(e.dir); err != nil {
		m.log.Error("delete vm directory", "dir", e.dir, "err", err)
	}
	m.mu.Lock()
	delete(m.vms, e.vm.ID)
	m.mu.Unlock()
	m.actMu.Lock()
	delete(m.activity, e.vm.ID)
	m.actMu.Unlock()
	return true
}

func (m *Manager) client(e *vmEntry) *firecracker.Client {
	return firecracker.New(filepath.Join(e.dir, apiSocket))
}

// Firecracker接続前のlisten完了保証
func (m *Manager) startUffdHandler(e *vmEntry, memPath string) (*os.Process, error) {
	sock := filepath.Join(e.dir, uffdSocket)
	if err := os.Remove(sock); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		return nil, err
	}
	ln.SetUnlinkOnClose(false)
	if err := os.Chown(sock, e.vm.UID, e.vm.UID); err != nil {
		ln.Close()
		return nil, err
	}
	lf, err := ln.File()
	ln.Close()
	if err != nil {
		return nil, err
	}
	defer lf.Close()
	// パス削除後の参照用
	mem, err := os.Open(memPath)
	if err != nil {
		return nil, err
	}
	defer mem.Close()
	logf, err := os.OpenFile(filepath.Join(e.dir, uffdLog), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	cmd := exec.Command(m.exe, UffdHandlerCommand)
	cmd.Dir = e.dir
	cmd.Stdout = logf
	cmd.Stderr = logf
	cmd.ExtraFiles = []*os.File{lf, mem}
	// orchestrator終了後のページフォルト処理継続
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start uffd handler: %w", err)
	}
	go cmd.Wait()
	return cmd.Process, nil
}

// 呼び出し側でe.mu取得済み, プール超過時はMAP_NORESERVEで起動後SIGBUS
func (m *Manager) reserveHugePages(e *vmEntry, check bool) error {
	n, err := hugePagesFor(filepath.Join(e.dir, configFile))
	if err != nil || n == 0 {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if check {
		total, err := hugePagesTotal()
		if err != nil {
			return err
		}
		used := 0
		for id, k := range m.hugeUsed {
			if id != e.vm.ID {
				used += k
			}
		}
		if used+n > total {
			return fmt.Errorf("vm %s needs %d hugepages but %d of %d are free: %w", e.vm.ID, n, total-used, total, ErrNoCapacity)
		}
	}
	m.hugeUsed[e.vm.ID] = n
	return nil
}

func (m *Manager) releaseHugePages(id string) {
	m.mu.Lock()
	delete(m.hugeUsed, id)
	m.mu.Unlock()
}

// 呼び出し側でe.mu取得済み, VMの世代のFirecrackerをjailer経由で起動
func (m *Manager) launch(ctx context.Context, e *vmEntry, withConfig bool) error {
	gen, err := m.genOf(e.vm.Image)
	if err != nil {
		return err
	}
	if err := m.allocUID(e); err != nil {
		return err
	}
	if err := clearJailArtifacts(e.dir); err != nil {
		return err
	}
	if err := m.chownJail(e, gen); err != nil {
		return err
	}
	stale, _ := filepath.Glob(filepath.Join(e.dir, vsockSocket+"_*"))
	for _, p := range append(stale, filepath.Join(e.dir, apiSocket), filepath.Join(e.dir, vsockSocket)) {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	args := []string{"--api-sock", apiSocket}
	if withConfig {
		args = append(args, "--config-file", configFile)
	}
	args = append(args, gen.img.Args...)

	logf, err := os.OpenFile(filepath.Join(e.dir, consoleLog), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	jargs, err := m.jailArgs(e, gen, args)
	if err != nil {
		logf.Close()
		return err
	}
	m.removeCgroup(e.vm.ID)
	cmd := exec.Command(m.exe, jargs...)
	cmd.Dir = e.dir
	cmd.Stdout = logf
	cmd.Stderr = logf
	// orchestrator再起動後もVM継続, bind mountはVM専用namespace内
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Unshareflags: syscall.CLONE_NEWNS}
	err = cmd.Start()
	logf.Close()
	if err != nil {
		return fmt.Errorf("start firecracker: %w", err)
	}
	wctx, cancel := context.WithTimeout(ctx, apiWaitTimeout)
	defer cancel()
	pid, err := waitJailer(wctx, cmd, e.dir)
	if err != nil {
		return fmt.Errorf("%w, see %s", err, filepath.Join(e.dir, consoleLog))
	}
	e.vm.PID = pid
	e.vm.InactiveSince = nil
	if err := writeJSON(filepath.Join(e.dir, vmFile), e.vm); err != nil {
		return err
	}
	m.touch(e.vm.ID)

	c := m.client(e)
	for {
		if _, err := c.Info(wctx); err == nil {
			return nil
		}
		// exec完了前のcommはjailer
		if !pidRunning(pid) {
			return fmt.Errorf("firecracker exited during startup, see %s", filepath.Join(e.dir, consoleLog))
		}
		select {
		case <-wctx.Done():
			return fmt.Errorf("firecracker api not ready: %w", wctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// 呼び出し側でe.mu取得済み, 失敗時は呼び出し側のkillで強制終了
func (m *Manager) shutdown(ctx context.Context, e *vmEntry) {
	if !processAlive(e.vm.PID, e.dir) {
		return
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, shutdownTimeout)
	defer cancel()
	c := m.client(e)
	if info, err := c.Info(ctx); err == nil && info.State == firecracker.StatePaused {
		if err := c.Resume(ctx); err != nil {
			m.log.Warn("resume before shutdown", "vm", e.vm.ID, "err", err)
			return
		}
	}
	var res struct {
		ExitCode int    `json:"exit_code"`
		Stderr   string `json:"stderr"`
	}
	// syncの完了後に応答, poweroffは非同期
	err := doJSON(ctx, filepath.Join(e.dir, vsockSocket), AgentPort, http.MethodPost, "/exec",
		map[string]string{"command": "sync && systemctl poweroff --no-block"}, &res)
	if err == nil && res.ExitCode != 0 {
		err = fmt.Errorf("exit code %d: %s", res.ExitCode, res.Stderr)
	}
	if err != nil {
		m.log.Warn("guest shutdown request failed, killing vm", "vm", e.vm.ID, "err", err)
		return
	}
	for processAlive(e.vm.PID, e.dir) {
		select {
		case <-ctx.Done():
			m.log.Warn("guest did not power off in time, killing vm", "vm", e.vm.ID)
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
	m.log.Info("guest powered off", "vm", e.vm.ID, "elapsed", time.Since(start))
}

// 呼び出し側でe.mu取得済み
func (m *Manager) kill(e *vmEntry) {
	pid := e.vm.PID
	if processAlive(pid, e.dir) {
		// PID namespaceのinitは親namespaceからのSIGTERM無視
		syscall.Kill(pid, syscall.SIGKILL)
		for processAlive(pid, e.dir) {
			time.Sleep(50 * time.Millisecond)
		}
	}
	m.killStray(e.vm.ID, jailedProcesses()[e.vm.ID])
	e.vm.PID = 0
	m.releaseHugePages(e.vm.ID)
}

func (m *Manager) state(ctx context.Context, e *vmEntry) State {
	if !processAlive(e.vm.PID, e.dir) {
		if e.hibernated() {
			return StateHibernated
		}
		return StateStopped
	}
	info, err := m.client(e).Info(ctx)
	if err != nil {
		return StateUnknown
	}
	switch info.State {
	case firecracker.StateRunning:
		return StateRunning
	case firecracker.StatePaused:
		return StatePaused
	default:
		return StateUnknown
	}
}

func (m *Manager) status(ctx context.Context, e *vmEntry, probe bool) VMStatus {
	st := VMStatus{
		VM:           e.vm,
		State:        m.state(ctx, e),
		VsockUDS:     filepath.Join(e.dir, vsockSocket),
		LastActiveAt: m.lastActive(e.vm.ID),
	}
	if probe {
		ready := false
		if st.State == StateRunning {
			pctx, cancel := context.WithTimeout(ctx, time.Second)
			ready = probeHTTP(pctx, st.VsockUDS, CDPPort, "/json/version")
			cancel()
		}
		st.Ready = &ready
	}
	return st
}

func (m *Manager) Get(ctx context.Context, id string, probe bool) (VMStatus, error) {
	e, err := m.lockEntry(id)
	if err != nil {
		return VMStatus{}, err
	}
	defer e.mu.Unlock()
	return m.status(ctx, e, probe), nil
}

func (m *Manager) Rename(ctx context.Context, id, name string) (VMStatus, error) {
	if err := ValidateName(name); err != nil {
		return VMStatus{}, err
	}
	e, err := m.lockEntry(id)
	if err != nil {
		return VMStatus{}, err
	}
	defer e.mu.Unlock()
	next := e.vm
	next.Name = name
	if err := writeJSON(filepath.Join(e.dir, vmFile), next); err != nil {
		return VMStatus{}, err
	}
	e.vm = next
	return m.status(ctx, e, false), nil
}

func (m *Manager) List(ctx context.Context) []VMStatus {
	m.mu.Lock()
	entries := make([]*vmEntry, 0, len(m.vms))
	for _, e := range m.vms {
		if !e.vm.BaseBuilder {
			entries = append(entries, e)
		}
	}
	m.mu.Unlock()
	out := make([]VMStatus, 0, len(entries))
	for _, e := range entries {
		e.mu.Lock()
		out = append(out, m.status(ctx, e, false))
		e.mu.Unlock()
	}
	slices.SortFunc(out, func(a, b VMStatus) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}

// Gateway中継用, 休止, 停止中VMは起動完了まで待機
func (m *Manager) EnsureRunning(ctx context.Context, id string) (string, error) {
	st, err := m.Get(ctx, id, false)
	if err != nil {
		return "", err
	}
	timeout := wakeTimeout
	switch st.State {
	case StateRunning:
		return st.VsockUDS, nil
	case StateHibernated:
	case StateStopped:
		timeout = bootTimeout
	default:
		return "", fmt.Errorf("vm %s is %s: %w", id, st.State, ErrConflict)
	}
	// 要求元切断時の起動処理中断防止
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	// 同時要求で起動済みの場合ErrConflict
	if _, err := m.Start(sctx, id); err != nil && !errors.Is(err, ErrConflict) {
		return "", err
	}
	wctx, wcancel := context.WithTimeout(ctx, timeout)
	defer wcancel()
	if _, err := m.WaitReady(wctx, id); err != nil {
		return "", err
	}
	return st.VsockUDS, nil
}

// CDPの応答で起動完了を判定
func (m *Manager) WaitReady(ctx context.Context, id string) (VMStatus, error) {
	for {
		st, err := m.Get(ctx, id, true)
		if err != nil {
			return st, err
		}
		if *st.Ready {
			return st, nil
		}
		if st.State == StateStopped {
			return st, fmt.Errorf("vm %s stopped before ready", id)
		}
		select {
		case <-ctx.Done():
			return st, fmt.Errorf("wait for vm %s: %w", id, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// 休止中VMは休止イメージから復帰, 停止中VMはディスク内容からコールドブート
func (m *Manager) Start(ctx context.Context, id string) (VMStatus, error) {
	e, err := m.lockEntry(id)
	if err != nil {
		return VMStatus{}, err
	}
	defer e.mu.Unlock()
	if processAlive(e.vm.PID, e.dir) {
		return VMStatus{}, fmt.Errorf("vm %s is already running: %w", id, ErrConflict)
	}
	if e.hibernated() {
		if err := m.wake(ctx, e); err != nil {
			return VMStatus{}, err
		}
		return m.status(ctx, e, false), nil
	}
	if err := m.reserveHugePages(e, true); err != nil {
		return VMStatus{}, err
	}
	if err := m.setupNetwork(e); err != nil {
		m.releaseHugePages(e.vm.ID)
		return VMStatus{}, err
	}
	if err := m.launch(ctx, e, true); err != nil {
		m.kill(e)
		return VMStatus{}, err
	}
	// ゲストのルートファイルシステムは非永続
	go m.ensureGuestCA(id)
	return m.status(ctx, e, false), nil
}

func (m *Manager) Stop(ctx context.Context, id string) (VMStatus, error) {
	e, err := m.lockEntry(id)
	if err != nil {
		return VMStatus{}, err
	}
	defer e.mu.Unlock()
	m.shutdown(ctx, e)
	m.kill(e)
	if err := writeJSON(filepath.Join(e.dir, vmFile), e.vm); err != nil {
		return VMStatus{}, err
	}
	if err := os.RemoveAll(e.hibernatePath()); err != nil {
		return VMStatus{}, err
	}
	return m.status(ctx, e, false), nil
}

func (m *Manager) Pause(ctx context.Context, id string) (VMStatus, error) {
	return m.setRunState(ctx, id, func(c *firecracker.Client) error { return c.Pause(ctx) })
}

func (m *Manager) Resume(ctx context.Context, id string) (VMStatus, error) {
	return m.setRunState(ctx, id, func(c *firecracker.Client) error { return c.Resume(ctx) })
}

func (m *Manager) setRunState(ctx context.Context, id string, fn func(*firecracker.Client) error) (VMStatus, error) {
	e, err := m.lockEntry(id)
	if err != nil {
		return VMStatus{}, err
	}
	defer e.mu.Unlock()
	if !processAlive(e.vm.PID, e.dir) {
		return VMStatus{}, fmt.Errorf("vm %s is %s: %w", id, m.state(ctx, e), ErrConflict)
	}
	if err := fn(m.client(e)); err != nil {
		return VMStatus{}, err
	}
	m.touch(id)
	return m.status(ctx, e, false), nil
}

func (m *Manager) Delete(ctx context.Context, id string) error {
	e, err := m.entry(id)
	if err != nil {
		return err
	}
	m.discard(e)
	m.log.Info("vm deleted", "id", id)
	m.pruneImages()
	return nil
}

// snapIDが空で生成
func (m *Manager) CreateSnapshot(ctx context.Context, id, snapID string) (Snapshot, error) {
	if snapID == "" {
		snapID = newID("snap")
	} else if !validID("snap", snapID) {
		return Snapshot{}, fmt.Errorf("invalid snapshot id %q: %w", snapID, ErrInvalid)
	}
	e, err := m.lockEntry(id)
	if err != nil {
		return Snapshot{}, err
	}
	defer e.mu.Unlock()
	snap := Snapshot{ID: snapID, VMID: id, Owner: e.vm.Owner, CreatedAt: time.Now().UTC(), Image: e.vm.Image, Shape: e.vm.Shape}
	sdir := filepath.Join(m.snapsDir(), snap.ID)
	m.snapMu.Lock()
	defer m.snapMu.Unlock()
	if _, ok := m.snaps[snapID]; ok {
		return Snapshot{}, fmt.Errorf("snapshot %s already exists: %w", snapID, ErrConflict)
	}
	err = m.snapshotTo(ctx, e, sdir)
	if err == nil {
		err = writeJSON(filepath.Join(sdir, snapshotFile), snap)
	}
	if err != nil {
		os.RemoveAll(sdir)
		return Snapshot{}, err
	}
	m.snaps[snap.ID] = &snap
	return snap, nil
}

// 呼び出し側でe.mu取得済み
func (m *Manager) snapshotTo(ctx context.Context, e *vmEntry, sdir string) error {
	if !processAlive(e.vm.PID, e.dir) {
		return fmt.Errorf("vm %s is %s: %w", e.vm.ID, m.state(ctx, e), ErrConflict)
	}
	if err := m.checkDisk(int64(e.vm.Shape.MemoryMiB) << 20); err != nil {
		return err
	}
	c := m.client(e)
	info, err := c.Info(ctx)
	if err != nil {
		return err
	}
	start := time.Now()
	if info.State == firecracker.StateRunning {
		if err := c.Pause(ctx); err != nil {
			return err
		}
		defer func() {
			if err := c.Resume(context.WithoutCancel(ctx)); err != nil {
				m.log.Error("resume after snapshot", "id", e.vm.ID, "err", err)
			}
			m.log.Info("snapshot created", "vm", e.vm.ID, "dir", sdir, "paused", time.Since(start))
		}()
	}
	if err := os.Mkdir(sdir, 0o755); err != nil {
		return err
	}
	if err := setNoCOW(sdir); err != nil {
		return err
	}
	// chroot内へ書出し後にreflink, サブボリューム間renameはEXDEV
	tmp := filepath.Join(e.dir, snapshotTmpDir)
	if err := m.jailWritableDir(e, tmp); err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := c.CreateSnapshot(ctx, firecracker.SnapshotCreateParams{
		SnapshotType: "Full",
		SnapshotPath: filepath.Join(snapshotTmpDir, vmStateFile),
		MemFilePath:  filepath.Join(snapshotTmpDir, memoryFile),
	}); err != nil {
		return err
	}
	for _, f := range []string{vmStateFile, memoryFile} {
		if err := reflink(filepath.Join(tmp, f), filepath.Join(sdir, f)); err != nil {
			return err
		}
	}
	gen, err := m.genOf(e.vm.Image)
	if err != nil {
		return err
	}
	for _, v := range gen.img.Volumes {
		if err := reflink(filepath.Join(e.dir, v.Image), filepath.Join(sdir, v.Image)); err != nil {
			return err
		}
	}
	return copyFile(filepath.Join(e.dir, configFile), filepath.Join(sdir, configFile))
}

func (m *Manager) GetSnapshot(id string) (Snapshot, error) {
	m.snapMu.RLock()
	defer m.snapMu.RUnlock()
	s, ok := m.snaps[id]
	if !ok || !validID("snap", id) {
		return Snapshot{}, ErrNotFound
	}
	return *s, nil
}

// 削除済みユーザ名の再利用検出用
func (m *Manager) HasOwner(owner string) bool {
	m.mu.Lock()
	entries := make([]*vmEntry, 0, len(m.vms))
	for _, e := range m.vms {
		entries = append(entries, e)
	}
	m.mu.Unlock()
	for _, e := range entries {
		e.mu.Lock()
		found := e.vm.Owner == owner
		e.mu.Unlock()
		if found {
			return true
		}
	}
	m.snapMu.RLock()
	defer m.snapMu.RUnlock()
	for _, s := range m.snaps {
		if s.Owner == owner {
			return true
		}
	}
	return false
}

// ユーザ名変更時の所有者付け替え
func (m *Manager) RenameOwner(from, to string) error {
	m.mu.Lock()
	entries := make([]*vmEntry, 0, len(m.vms))
	for _, e := range m.vms {
		entries = append(entries, e)
	}
	m.mu.Unlock()
	for _, e := range entries {
		e.mu.Lock()
		var err error
		if e.vm.Owner == from && !e.deleted {
			e.vm.Owner = to
			err = writeJSON(filepath.Join(e.dir, vmFile), e.vm)
		}
		e.mu.Unlock()
		if err != nil {
			return err
		}
	}
	m.snapMu.Lock()
	defer m.snapMu.Unlock()
	for id, s := range m.snaps {
		if s.Owner == from {
			s.Owner = to
			if err := writeJSON(filepath.Join(m.snapsDir(), id, snapshotFile), s); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Manager) ListSnapshots() []Snapshot {
	m.snapMu.RLock()
	defer m.snapMu.RUnlock()
	out := make([]Snapshot, 0, len(m.snaps))
	for _, s := range m.snaps {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b Snapshot) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}

// 復帰済みVMのuffdハンドラがメモリファイルをmmap済み
func (m *Manager) DeleteSnapshot(id string) error {
	if !validID("snap", id) {
		return ErrNotFound
	}
	m.snapMu.Lock()
	if _, ok := m.snaps[id]; !ok {
		m.snapMu.Unlock()
		return ErrNotFound
	}
	if err := os.RemoveAll(filepath.Join(m.snapsDir(), id)); err != nil {
		m.snapMu.Unlock()
		return err
	}
	delete(m.snaps, id)
	m.snapMu.Unlock()
	m.log.Info("snapshot deleted", "id", id)
	m.pruneImages()
	return nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}
