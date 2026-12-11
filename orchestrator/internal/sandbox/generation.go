package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	imageFile     = "image.json"
	imageInfoFile = "info.json"
)

// VM, スナップショット作成時のイメージ世代
type ImageInfo struct {
	ID                 string    `json:"id"`
	Source             string    `json:"source,omitempty"`
	FirecrackerVersion string    `json:"firecracker_version"`
	SnapshotFormat     string    `json:"snapshot_format"`
	KernelVersion      string    `json:"kernel_version"`
	Arch               string    `json:"arch"`
	CPUTemplate        string    `json:"cpu_template"`
	RegisteredAt       time.Time `json:"registered_at"`
}

type ImageStatus struct {
	ImageInfo
	Current   bool `json:"current"`
	VMs       int  `json:"vms"`
	Snapshots int  `json:"snapshots"`
}

type generation struct {
	info ImageInfo
	img  *Image
	dir  string
}

func (m *Manager) imagesDir() string { return filepath.Join(m.root, "images") }

func (m *Manager) loadGenerations(ctx context.Context, source string) error {
	cur, err := m.registerImage(ctx, source)
	if err != nil {
		return err
	}
	m.current = cur
	m.img = cur.img
	m.gens[cur.info.ID] = cur
	entries, err := os.ReadDir(m.imagesDir())
	if err != nil {
		return err
	}
	for _, ent := range entries {
		dir := filepath.Join(m.imagesDir(), ent.Name())
		if strings.HasSuffix(ent.Name(), ".tmp") {
			os.RemoveAll(dir)
			continue
		}
		if _, ok := m.gens[ent.Name()]; ok {
			continue
		}
		gen, err := loadGeneration(dir)
		if err != nil {
			m.log.Warn("skip image generation", "dir", dir, "err", err)
			continue
		}
		m.gens[gen.info.ID] = gen
	}
	m.log.Info("image generations loaded", "current", cur.info.ID, "source", cur.info.Source, "generations", len(m.gens))
	return nil
}

func (m *Manager) registerImage(ctx context.Context, source string) (*generation, error) {
	src, err := openImageSource(source)
	if err != nil {
		return nil, err
	}
	return m.register(ctx, src)
}

// 同一マニフェストの世代は再取得なし
func (m *Manager) register(ctx context.Context, src imageSource) (*generation, error) {
	raw, err := src.manifest(ctx)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(m.imagesDir(), 0o755); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	id := hex.EncodeToString(sum[:8])
	dir := filepath.Join(m.imagesDir(), id)
	if gen, err := loadGeneration(dir); err == nil {
		return gen, nil
	}
	img, err := ParseImage(raw)
	if err != nil {
		return nil, err
	}
	if img.Arch != hostArch() {
		return nil, fmt.Errorf("image %s is for %s, host is %s", src, img.Arch, hostArch())
	}
	if err := m.checkDisk(0); err != nil {
		return nil, err
	}
	tmp := dir + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return nil, err
	}
	if err := os.Mkdir(tmp, 0o755); err != nil {
		return nil, err
	}
	info, err := m.importImage(ctx, src, img, raw, id, tmp)
	if err == nil {
		err = os.Rename(tmp, dir)
	}
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	m.log.Info("image generation registered", "id", id, "source", info.Source,
		"firecracker", info.FirecrackerVersion, "kernel", info.KernelVersion)
	return &generation{info: info, img: img, dir: dir}, nil
}

func (m *Manager) importImage(ctx context.Context, src imageSource, img *Image, raw []byte, id, dir string) (ImageInfo, error) {
	for _, name := range slices.Sorted(maps.Keys(img.Files)) {
		mode := os.FileMode(0o644)
		if name == img.Firecracker || name == img.Jailer {
			mode = 0o755
		}
		start := time.Now()
		if err := src.fetch(ctx, name, img.Files[name], filepath.Join(dir, name), mode); err != nil {
			return ImageInfo{}, err
		}
		m.log.Info("image file fetched", "id", id, "file", name, "elapsed", time.Since(start))
	}
	if err := os.WriteFile(filepath.Join(dir, imageFile), raw, 0o644); err != nil {
		return ImageInfo{}, err
	}
	info := ImageInfo{
		ID:            id,
		Source:        src.String(),
		KernelVersion: img.KernelVersion,
		Arch:          img.Arch,
		CPUTemplate:   cpuTemplate(img.Config),
		RegisteredAt:  time.Now().UTC(),
	}
	fc := filepath.Join(dir, img.Firecracker)
	var err error
	if info.FirecrackerVersion, err = firecrackerOutput(fc, "--version"); err != nil {
		return ImageInfo{}, err
	}
	info.FirecrackerVersion = strings.TrimPrefix(info.FirecrackerVersion, "Firecracker ")
	if info.SnapshotFormat, err = firecrackerOutput(fc, "--snapshot-version"); err != nil {
		return ImageInfo{}, err
	}
	return info, writeJSON(filepath.Join(dir, imageInfoFile), info)
}

func loadGeneration(dir string) (*generation, error) {
	var info ImageInfo
	if err := readJSON(filepath.Join(dir, imageInfoFile), &info); err != nil {
		return nil, err
	}
	img, err := LoadImage(filepath.Join(dir, imageFile))
	if err != nil {
		return nil, err
	}
	return &generation{info: info, img: img, dir: dir}, nil
}

func hostArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	}
	return runtime.GOARCH
}

func cpuTemplate(config json.RawMessage) string {
	var cfg struct {
		MachineConfig struct {
			CPUTemplate string `json:"cpu_template"`
		} `json:"machine-config"`
		CPUConfig json.RawMessage `json:"cpu-config"`
	}
	if json.Unmarshal(config, &cfg) == nil {
		if len(cfg.CPUConfig) > 0 {
			return "Custom"
		}
		if cfg.MachineConfig.CPUTemplate != "" {
			return cfg.MachineConfig.CPUTemplate
		}
	}
	return "None"
}

// 先頭の空でない行, 後続は終了ログ
func firecrackerOutput(bin string, flag string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, flag)
	cmd.Dir = os.TempDir()
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", bin, flag, err)
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			return line, nil
		}
	}
	return "", fmt.Errorf("%s %s: empty output", bin, flag)
}

// 起動可否の確認含む
func (m *Manager) genOf(info ImageInfo) (*generation, error) {
	m.genMu.Lock()
	gen, ok := m.gens[info.ID]
	m.genMu.Unlock()
	if !ok {
		return nil, fmt.Errorf("image generation %s is not registered: %w", info.ID, ErrConflict)
	}
	if gen.info.Arch != hostArch() {
		return nil, fmt.Errorf("image generation %s is for %s, host is %s: %w", info.ID, gen.info.Arch, hostArch(), ErrConflict)
	}
	if _, err := os.Stat(filepath.Join(gen.dir, gen.img.Firecracker)); err != nil {
		return nil, fmt.Errorf("image generation %s: firecracker missing: %w", info.ID, ErrConflict)
	}
	return gen, nil
}

// 現行世代, VM, スナップショット参照中の世代は保持
func (m *Manager) pruneImages() {
	refs := map[string]bool{m.current.info.ID: true}
	m.mu.Lock()
	for _, e := range m.vms {
		refs[e.vm.Image.ID] = true
	}
	m.mu.Unlock()
	m.snapMu.RLock()
	for _, s := range m.snaps {
		refs[s.Image.ID] = true
	}
	m.snapMu.RUnlock()

	m.genMu.Lock()
	defer m.genMu.Unlock()
	for id := range m.gens {
		if refs[id] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(m.imagesDir(), id)); err != nil {
			m.log.Error("remove image generation", "id", id, "err", err)
			continue
		}
		delete(m.gens, id)
		m.log.Info("image generation removed", "id", id)
	}
}

func (m *Manager) ListImages() []ImageStatus {
	vms, snaps := map[string]int{}, map[string]int{}
	m.mu.Lock()
	for _, e := range m.vms {
		if !e.vm.BaseBuilder {
			vms[e.vm.Image.ID]++
		}
	}
	m.mu.Unlock()
	m.snapMu.RLock()
	for _, s := range m.snaps {
		snaps[s.Image.ID]++
	}
	m.snapMu.RUnlock()
	m.genMu.Lock()
	out := make([]ImageStatus, 0, len(m.gens))
	for id, gen := range m.gens {
		out = append(out, ImageStatus{ImageInfo: gen.info, Current: id == m.current.info.ID, VMs: vms[id], Snapshots: snaps[id]})
	}
	m.genMu.Unlock()
	slices.SortFunc(out, func(a, b ImageStatus) int { return a.RegisteredAt.Compare(b.RegisteredAt) })
	return out
}
