package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path"
	"regexp"
)

type Image struct {
	Arch          string          `json:"arch"`
	Firecracker   string          `json:"firecracker"`
	Jailer        string          `json:"jailer"`
	Args          []string        `json:"args"`
	KernelVersion string          `json:"kernelVersion"`
	Config        json.RawMessage `json:"config"`
	Volumes       []Volume        `json:"volumes"`
	Network       *ImageNetwork   `json:"network"`
	// firecracker設定からファイル名で参照
	Files map[string]string `json:"files"`
}

type Volume struct {
	Image         string   `json:"image"`
	SizeMiB       int64    `json:"size"`
	FSType        string   `json:"fsType"`
	Label         *string  `json:"label"`
	MkfsExtraArgs []string `json:"mkfsExtraArgs"`
}

var sha256Digest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func LoadImage(p string) (*Image, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	img, err := ParseImage(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return img, nil
}

func ParseImage(data []byte) (*Image, error) {
	var img Image
	if err := json.Unmarshal(data, &img); err != nil {
		return nil, fmt.Errorf("parse image: %w", err)
	}
	if img.Arch == "" || len(img.Config) == 0 {
		return nil, errors.New("image: arch and config are required")
	}
	for name, d := range img.Files {
		if !isPlainFileName(name) || name == imageFile || name == imageInfoFile {
			return nil, fmt.Errorf("image: invalid file name %q", name)
		}
		if !sha256Digest.MatchString(d) {
			return nil, fmt.Errorf("image: invalid digest for %s: %q", name, d)
		}
	}
	for _, exe := range []string{img.Firecracker, img.Jailer} {
		if _, ok := img.Files[exe]; !ok {
			return nil, fmt.Errorf("image: firecracker and jailer must be image files: %q", exe)
		}
	}
	if n := img.Network; n != nil {
		if n.Tap == "" || len(n.Tap) > 15 {
			return nil, fmt.Errorf("image: invalid tap name %q", n.Tap)
		}
		if _, err := netip.ParsePrefix(n.HostAddress); err != nil {
			return nil, fmt.Errorf("image: invalid network host address: %w", err)
		}
	}
	volumes := map[string]bool{}
	for _, v := range img.Volumes {
		// jail内のイメージのマウント先と衝突
		if !isPlainFileName(v.Image) || v.Image == path.Base(jailImageDir) {
			return nil, fmt.Errorf("image: volume path must be a plain file name: %q", v.Image)
		}
		if _, ok := img.Files[v.Image]; ok {
			return nil, fmt.Errorf("image: volume %q collides with an image file", v.Image)
		}
		volumes[v.Image] = true
	}
	err := img.mapConfigPaths(func(p string, boot bool) (string, error) {
		if _, ok := img.Files[p]; ok || (!boot && volumes[p]) {
			return p, nil
		}
		return "", fmt.Errorf("image: config references %q, which is neither an image file nor a volume", p)
	})
	if err != nil {
		return nil, err
	}
	return &img, nil
}

func (img *Image) mapConfigPaths(f func(p string, boot bool) (string, error)) error {
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(img.Config, &cfg); err != nil {
		return fmt.Errorf("parse firecracker config: %w", err)
	}
	_, err := mapConfigPaths(cfg, f)
	return err
}

func mapConfigPaths(cfg map[string]json.RawMessage, f func(p string, boot bool) (string, error)) (map[string]json.RawMessage, error) {
	var boot map[string]any
	if err := json.Unmarshal(cfg["boot-source"], &boot); err != nil {
		return nil, fmt.Errorf("firecracker config has no boot-source: %w", err)
	}
	for _, key := range []string{"kernel_image_path", "initrd_path"} {
		p, ok := boot[key].(string)
		if !ok {
			if key == "kernel_image_path" {
				return nil, errors.New("firecracker config has no kernel_image_path")
			}
			continue
		}
		mapped, err := f(p, true)
		if err != nil {
			return nil, err
		}
		boot[key] = mapped
	}
	var drives []map[string]any
	if raw, ok := cfg["drives"]; ok {
		if err := json.Unmarshal(raw, &drives); err != nil {
			return nil, fmt.Errorf("parse drives: %w", err)
		}
	}
	for _, d := range drives {
		p, _ := d["path_on_host"].(string)
		mapped, err := f(p, false)
		if err != nil {
			return nil, err
		}
		d["path_on_host"] = mapped
	}
	out := make(map[string]json.RawMessage, len(cfg))
	for k, v := range cfg {
		out[k] = v
	}
	var err error
	if out["boot-source"], err = json.Marshal(boot); err != nil {
		return nil, err
	}
	if drives != nil {
		if out["drives"], err = json.Marshal(drives); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (img *Image) vmConfig(hugePages string, shape Shape) ([]byte, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(img.Config, &raw); err != nil {
		return nil, fmt.Errorf("parse firecracker config: %w", err)
	}
	// ボリュームはchroot直下の相対パス
	raw, err := mapConfigPaths(raw, func(p string, _ bool) (string, error) {
		if _, ok := img.Files[p]; ok {
			return path.Join(jailImageDir, p), nil
		}
		return p, nil
	})
	if err != nil {
		return nil, err
	}
	// ネットワーク定義なし時のTAP不在による起動失敗回避
	if img.Network == nil {
		delete(raw, "network-interfaces")
	}
	var mc map[string]any
	if err := json.Unmarshal(raw["machine-config"], &mc); err != nil || mc == nil {
		return nil, errors.New("firecracker config has no machine-config")
	}
	mc["vcpu_count"] = shape.VCPUs
	mc["mem_size_mib"] = shape.MemoryMiB
	if hugePages != "" {
		mc["huge_pages"] = hugePages
	}
	if raw["machine-config"], err = json.Marshal(mc); err != nil {
		return nil, err
	}
	return json.MarshalIndent(raw, "", "  ")
}

type machineConfig struct {
	MemSizeMiB int    `json:"mem_size_mib"`
	HugePages  string `json:"huge_pages"`
}

// 2MiB hugepage必要数
func hugePagesFor(configPath string) (int, error) {
	var cfg struct {
		MachineConfig machineConfig `json:"machine-config"`
	}
	if err := readJSON(configPath, &cfg); err != nil {
		return 0, err
	}
	if cfg.MachineConfig.HugePages != "2M" {
		return 0, nil
	}
	return cfg.MachineConfig.MemSizeMiB / 2, nil
}

func isPlainFileName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		if r == '/' || r == 0 {
			return false
		}
	}
	return true
}
