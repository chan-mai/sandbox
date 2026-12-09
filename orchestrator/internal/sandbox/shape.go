package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/chan-mai/sandbox/orchestrator/internal/egress"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// 作成後変更不可, スナップショット復帰時は元VMの値
type Shape struct {
	VCPUs     int `json:"vcpus"`
	MemoryMiB int `json:"memory_mib"`
}

func (s Shape) String() string { return fmt.Sprintf("%dx%d", s.VCPUs, s.MemoryMiB) }

// 形式: <vCPU数>x<メモリMiB>, カンマ区切り
func ParseShapes(v string) ([]Shape, error) {
	var out []Shape
	for f := range strings.SplitSeq(v, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		c, mem, ok := strings.Cut(f, "x")
		vcpus, err1 := strconv.Atoi(c)
		mib, err2 := strconv.Atoi(mem)
		if !ok || err1 != nil || err2 != nil {
			return nil, fmt.Errorf("invalid shape %q, want <vcpus>x<memory_mib>", f)
		}
		s := Shape{VCPUs: vcpus, MemoryMiB: mib}
		if err := s.validate(); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// Firecracker上限32 vCPU, hugepage単位2MiB
func (s Shape) validate() error {
	if s.VCPUs < 1 || s.VCPUs > 32 || s.MemoryMiB < 128 || s.MemoryMiB%2 != 0 {
		return fmt.Errorf("invalid shape %s: vcpus must be 1-32, memory_mib at least 128 and even", s)
	}
	return nil
}

func configShape(config json.RawMessage) (Shape, error) {
	var cfg struct {
		MachineConfig struct {
			VCPUs     int `json:"vcpu_count"`
			MemoryMiB int `json:"mem_size_mib"`
		} `json:"machine-config"`
	}
	if err := json.Unmarshal(config, &cfg); err != nil {
		return Shape{}, err
	}
	s := Shape{VCPUs: cfg.MachineConfig.VCPUs, MemoryMiB: cfg.MachineConfig.MemoryMiB}
	if s.VCPUs == 0 || s.MemoryMiB == 0 {
		return Shape{}, errors.New("firecracker config has no vcpu_count or mem_size_mib")
	}
	return s, nil
}

func (m *Manager) DefaultShape() Shape { return m.allowedShapes()[0] }

// 先頭は現行イメージの既定値
func (m *Manager) allowedShapes() []Shape {
	def, _ := configShape(m.img.Config)
	out := []Shape{def}
	for _, s := range m.opts.Shapes {
		if s != def {
			out = append(out, s)
		}
	}
	return out
}

type CreateOptions struct {
	// nil時は現行イメージの既定値
	Shape *Shape
	// 秒, nil時は-idle-hibernate, 0で自動休止無効
	IdleTimeout *int
	// 空で名前なし
	Name string
	// 空は所有者なし, 管理者のみ操作可
	Owner string
	// 空で生成, gatewayの全ノード内一意ID
	ID string
	// nilで全通信拒否
	Egress *egress.Policy
	// VM単位の環境変数, スナップショットに未保存
	Env map[string]string
}

const maxIdleTimeout = 7 * 24 * time.Hour

func (m *Manager) resolveShape(o CreateOptions) (Shape, error) {
	allowed := m.allowedShapes()
	if o.Shape == nil {
		return allowed[0], nil
	}
	for _, s := range allowed {
		if s == *o.Shape {
			return s, nil
		}
	}
	names := make([]string, len(allowed))
	for i, s := range allowed {
		names[i] = s.String()
	}
	return Shape{}, fmt.Errorf("shape %s is not allowed, allowed: %s: %w", o.Shape, strings.Join(names, ", "), ErrInvalid)
}

func validateIdleTimeout(v *int) error {
	if v != nil && (*v < 0 || time.Duration(*v)*time.Second > maxIdleTimeout) {
		return fmt.Errorf("idle_timeout must be between 0 and %d seconds: %w", int(maxIdleTimeout.Seconds()), ErrInvalid)
	}
	return nil
}

const maxNameLength = 64

func ValidateName(name string) error {
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxNameLength {
		return fmt.Errorf("name must be valid UTF-8 of at most %d characters: %w", maxNameLength, ErrInvalid)
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("name must not have leading or trailing whitespace: %w", ErrInvalid)
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("name must not contain control characters: %w", ErrInvalid)
	}
	return nil
}

// 0で自動休止無効
func (m *Manager) idleTimeoutOf(vm VM) time.Duration {
	if vm.IdleTimeout != nil {
		return time.Duration(*vm.IdleTimeout) * time.Second
	}
	return m.opts.IdleHibernate
}
