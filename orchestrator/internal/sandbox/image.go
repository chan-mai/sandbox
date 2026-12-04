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
func (img *Image) vmConfig() ([]byte, error) {
	var cfg map[string]any
	if err := json.Unmarshal(img.Config, &cfg); err != nil {
		return nil, fmt.Errorf("parse firecracker config: %w", err)
	}
	delete(cfg, "network-interfaces")
	return json.MarshalIndent(cfg, "", "  ")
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
