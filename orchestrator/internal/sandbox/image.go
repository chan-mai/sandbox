package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

type Image struct {
	Firecracker string          `json:"firecracker"`
	Args        []string        `json:"args"`
	Config      json.RawMessage `json:"config"`
	Volumes     []Volume        `json:"volumes"`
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
	for _, v := range img.Volumes {
		if !isPlainFileName(v.Image) {
			return nil, fmt.Errorf("image: volume path must be a plain file name: %q", v.Image)
		}
	}
	return &img, nil
}

// NIC除外, TAP割り当て未実装
func (img *Image) vmConfig(hugePages string) ([]byte, error) {
	var cfg map[string]any
	if err := json.Unmarshal(img.Config, &cfg); err != nil {
		return nil, fmt.Errorf("parse firecracker config: %w", err)
	}
	delete(cfg, "network-interfaces")
	if hugePages != "" {
		mc, ok := cfg["machine-config"].(map[string]any)
		if !ok {
			return nil, errors.New("firecracker config has no machine-config")
		}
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
