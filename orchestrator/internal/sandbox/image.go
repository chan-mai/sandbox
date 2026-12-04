package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
)

type Image struct {
	Firecracker   string          `json:"firecracker"`
	Args          []string        `json:"args"`
	KernelVersion string          `json:"kernelVersion"`
	JailPaths     []string        `json:"jailPaths"`
	Config        json.RawMessage `json:"config"`
	Volumes       []Volume        `json:"volumes"`
	Network       *ImageNetwork   `json:"network"`
}

type Volume struct {
	Image         string   `json:"image"`
	SizeMiB       int64    `json:"size"`
	FSType        string   `json:"fsType"`
	Label         *string  `json:"label"`
	MkfsExtraArgs []string `json:"mkfsExtraArgs"`
}

func LoadImage(path string) (*Image, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var img Image
	if err := json.Unmarshal(data, &img); err != nil {
		return nil, fmt.Errorf("parse image %s: %w", path, err)
	}
	if img.Firecracker == "" || len(img.Config) == 0 {
		return nil, errors.New("image: firecracker and config are required")
	}
	if n := img.Network; n != nil {
		if n.Tap == "" || len(n.Tap) > 15 {
			return nil, fmt.Errorf("image: invalid tap name %q", n.Tap)
		}
		if _, err := netip.ParsePrefix(n.HostAddress); err != nil {
			return nil, fmt.Errorf("image: invalid network host address: %w", err)
		}
	}
	for _, v := range img.Volumes {
		if !isPlainFileName(v.Image) {
			return nil, fmt.Errorf("image: volume path must be a plain file name: %q", v.Image)
		}
	}
	return &img, nil
}

func (img *Image) vmConfig(hugePages string, shape Shape) ([]byte, error) {
	var cfg map[string]any
	if err := json.Unmarshal(img.Config, &cfg); err != nil {
		return nil, fmt.Errorf("parse firecracker config: %w", err)
	}
	// ネットワーク定義なし時のTAP不在による起動失敗回避
	if img.Network == nil {
		delete(cfg, "network-interfaces")
	}
	mc, ok := cfg["machine-config"].(map[string]any)
	if !ok {
		return nil, errors.New("firecracker config has no machine-config")
	}
	mc["vcpu_count"] = shape.VCPUs
	mc["mem_size_mib"] = shape.MemoryMiB
	if hugePages != "" {
		mc["huge_pages"] = hugePages
	}
	return json.MarshalIndent(cfg, "", "  ")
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
