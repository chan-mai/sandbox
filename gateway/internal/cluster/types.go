package cluster

import (
	"encoding/json"
	"fmt"
	"time"
)

type Shape struct {
	VCPUs     int `json:"vcpus"`
	MemoryMiB int `json:"memory_mib"`
}

func (s Shape) String() string { return fmt.Sprintf("%dx%d", s.VCPUs, s.MemoryMiB) }

// orchestratorのVMStatusから内部情報を除外
type VM struct {
	ID           string          `json:"id"`
	Name         string          `json:"name,omitempty"`
	Owner        string          `json:"owner,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	SnapshotID   string          `json:"snapshot_id,omitempty"`
	Image        json.RawMessage `json:"image"`
	Shape        Shape           `json:"shape"`
	IdleTimeout  *int            `json:"idle_timeout,omitempty"`
	State        string          `json:"state"`
	Ready        *bool           `json:"ready,omitempty"`
	LastActiveAt *time.Time      `json:"last_active_at,omitempty"`
	Node         string          `json:"node"`
	// プリセット, 保存済みポリシのID, custom
	EgressPolicy string `json:"egress_policy,omitempty"`
	// 値はゲスト内のみ保持
	EnvKeys []string `json:"env_keys,omitempty"`
}

type Snapshot struct {
	ID        string          `json:"id"`
	VMID      string          `json:"vm_id"`
	Owner     string          `json:"owner,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	Image     json.RawMessage `json:"image"`
	Shape     Shape           `json:"shape"`
	Node      string          `json:"node"`
}

type Capacity struct {
	VCPUs          int     `json:"vcpus"`
	VCPUsAllocated int     `json:"vcpus_allocated"`
	MemoryMiB      int     `json:"memory_mib"`
	MemoryFreeMiB  int     `json:"memory_free_mib"`
	Shapes         []Shape `json:"shapes"`
	VMs            int     `json:"vms"`
	Snapshots      int     `json:"snapshots"`
	// 未対応のorchestratorは0
	DiskBytes     int64 `json:"disk_bytes,omitempty"`
	DiskFreeBytes int64 `json:"disk_free_bytes,omitempty"`
}

// 未満のorchestratorは接続拒否
const minNodeAPIVersion = 1

// GET /v1/nodeの応答
type NodeInfo struct {
	Version string `json:"version"`
	// 未対応のorchestratorは0
	APIVersion int      `json:"api_version"`
	SelfUpdate bool     `json:"self_update,omitempty"`
	Capacity   Capacity `json:"capacity"`
}

type NodeStatus string

const (
	// 参加前
	StatusPending NodeStatus = "pending"
	StatusOnline  NodeStatus = "online"
	StatusOffline NodeStatus = "offline"
)

type NodeView struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	CreatedAt     time.Time  `json:"created_at"`
	Status        NodeStatus `json:"status"`
	ConnectedAt   *time.Time `json:"connected_at,omitempty"`
	LastSeenAt    *time.Time `json:"last_seen_at,omitempty"`
	Address       string     `json:"address,omitempty"`
	CertExpiresAt *time.Time `json:"cert_expires_at,omitempty"`
	Version       string     `json:"version,omitempty"`
	Capacity      *Capacity  `json:"capacity,omitempty"`
}

// VM作成, 復元の要求本文
type CreateRequest struct {
	VCPUs       *int            `json:"vcpus,omitempty"`
	MemoryMiB   *int            `json:"memory_mib,omitempty"`
	IdleTimeout *int            `json:"idle_timeout,omitempty"`
	Name        string          `json:"name,omitempty"`
	Owner       string          `json:"owner,omitempty"`
	ID          string          `json:"id,omitempty"`
	Egress      json.RawMessage `json:"egress,omitempty"`
	// orchestratorへはEgressへ解決して送信
	EgressPolicy string            `json:"-"`
	Env          map[string]string `json:"env,omitempty"`
}
