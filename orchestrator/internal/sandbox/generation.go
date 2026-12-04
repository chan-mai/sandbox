package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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
	nixStoreDir   = "/nix/store/"
)

// VM, スナップショット作成時のイメージ世代
type ImageInfo struct {
	ID                 string    `json:"id"`
	StorePath          string    `json:"store_path,omitempty"`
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
}

func (m *Manager) imagesDir() string { return filepath.Join(m.root, "images") }

func (m *Manager) loadGenerations(imagePath string) error {
	if err := os.MkdirAll(m.imagesDir(), 0o755); err != nil {
		return err
	}
	cur, err := m.registerImage(imagePath)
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
	for _, gen := range m.gens {
		if err := m.ensureGCRoot(gen.info); err != nil {
			return fmt.Errorf("gc root for image %s: %w", gen.info.ID, err)
		}
	}
	m.log.Info("image generations loaded", "current", cur.info.ID, "store_path", cur.info.StorePath, "generations", len(m.gens))
	return nil
}

func (m *Manager) registerImage(path string) (*generation, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	id := hex.EncodeToString(sum[:8])
	dir := filepath.Join(m.imagesDir(), id)
	if gen, err := loadGeneration(dir); err == nil {
		return gen, nil
	}
	img, err := LoadImage(path)
	if err != nil {
		return nil, err
	}
	info := ImageInfo{
		ID:            id,
		StorePath:     storePathOf(path),
		KernelVersion: img.KernelVersion,
		Arch:          hostArch(),
		CPUTemplate:   cpuTemplate(img.Config),
		RegisteredAt:  time.Now().UTC(),
	}
	if info.FirecrackerVersion, err = firecrackerOutput(img.Firecracker, "--version"); err != nil {
		return nil, err
	}
	info.FirecrackerVersion = strings.TrimPrefix(info.FirecrackerVersion, "Firecracker ")
	if info.SnapshotFormat, err = firecrackerOutput(img.Firecracker, "--snapshot-version"); err != nil {
		return nil, err
	}
	tmp := dir + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return nil, err
	}
	err = os.Mkdir(tmp, 0o755)
	if err == nil {
		err = os.WriteFile(filepath.Join(tmp, imageFile), raw, 0o644)
	}
	if err == nil {
		err = writeJSON(filepath.Join(tmp, imageInfoFile), info)
	}
	if err == nil {
		err = os.Rename(tmp, dir)
	}
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	m.log.Info("image generation registered", "id", id, "store_path", info.StorePath,
		"firecracker", info.FirecrackerVersion, "kernel", info.KernelVersion)
	return &generation{info: info, img: img}, nil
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
	return &generation{info: info, img: img}, nil
}

// storeパス外は空文字, GC root対象外
func storePathOf(path string) string {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	rest, ok := strings.CutPrefix(real, nixStoreDir)
	if !ok {
		return ""
	}
	name, _, _ := strings.Cut(rest, "/")
	return nixStoreDir + name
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

func (m *Manager) gcRootPath(id string) string { return filepath.Join(m.opts.GCRootDir, id) }

func (m *Manager) ensureGCRoot(info ImageInfo) error {
	if info.StorePath == "" || m.opts.GCRootDir == "" {
		if info.StorePath == "" {
			m.log.Warn("image is outside the nix store, no gc root", "id", info.ID)
		}
		return nil
	}
	if err := os.MkdirAll(m.opts.GCRootDir, 0o755); err != nil {
		return err
	}
	link := m.gcRootPath(info.ID)
	if cur, err := os.Readlink(link); err == nil && cur == info.StorePath {
		return nil
	}
	tmp := link + ".tmp"
	os.Remove(tmp)
	if err := os.Symlink(info.StorePath, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, link)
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
	if len(gen.img.JailPaths) == 0 {
		return nil, fmt.Errorf("image generation %s has no jailPaths, rebuild the image: %w", info.ID, ErrConflict)
	}
	if _, err := os.Stat(gen.img.Firecracker); err != nil {
		return nil, fmt.Errorf("image generation %s: firecracker missing from nix store: %w", info.ID, ErrConflict)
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
	if m.opts.GCRootDir == "" {
		return
	}
	links, err := os.ReadDir(m.opts.GCRootDir)
	if err != nil {
		return
	}
	for _, l := range links {
		if _, ok := m.gens[l.Name()]; !ok {
			if err := os.Remove(m.gcRootPath(l.Name())); err != nil {
				m.log.Error("remove gc root", "name", l.Name(), "err", err)
			}
		}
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
