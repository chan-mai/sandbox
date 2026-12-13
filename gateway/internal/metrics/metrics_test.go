package metrics

import (
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/chan-mai/sandbox/gateway/internal/cluster"
)

type nodes []cluster.NodeView

func (n nodes) Nodes() []cluster.NodeView { return n }

func (n nodes) UpdateFailures() uint64 { return 0 }

func TestNodeCollectorReportsCapacityOfOnlineNodes(t *testing.T) {
	exp := time.Unix(1700000000, 0)
	c := &nodeCollector{nodes: nodes{
		{Name: "a", Status: cluster.StatusOnline, Version: "1.2.3", CertExpiresAt: &exp, Capacity: &cluster.Capacity{
			VCPUs: 8, VCPUsAllocated: 2, MemoryMiB: 1024, MemoryFreeMiB: 512, VMs: 3, Snapshots: 1, DiskBytes: 4096, DiskFreeBytes: 1024,
		}},
		{Name: "b", Status: cluster.StatusOffline, Capacity: &cluster.Capacity{VCPUs: 4}},
	}}
	want := `
# HELP sandbox_node_up Whether the orchestrator node is connected to the gateway.
# TYPE sandbox_node_up gauge
sandbox_node_up{node="a"} 1
sandbox_node_up{node="b"} 0
# HELP sandbox_node_info Orchestrator version of the node.
# TYPE sandbox_node_info gauge
sandbox_node_info{node="a",version="1.2.3"} 1
# HELP sandbox_node_vcpus Host CPUs of the node.
# TYPE sandbox_node_vcpus gauge
sandbox_node_vcpus{node="a"} 8
# HELP sandbox_node_memory_free_bytes Memory of the node not used by VMs.
# TYPE sandbox_node_memory_free_bytes gauge
sandbox_node_memory_free_bytes{node="a"} 5.36870912e+08
# HELP sandbox_node_cert_expiry_timestamp_seconds Expiry of the node client certificate in use.
# TYPE sandbox_node_cert_expiry_timestamp_seconds gauge
sandbox_node_cert_expiry_timestamp_seconds{node="a"} 1.7e+09
# HELP sandbox_node_disk_free_bytes Free space of the filesystem holding the orchestrator state directory.
# TYPE sandbox_node_disk_free_bytes gauge
sandbox_node_disk_free_bytes{node="a"} 1024
`
	names := []string{"sandbox_node_up", "sandbox_node_info", "sandbox_node_vcpus", "sandbox_node_memory_free_bytes", "sandbox_node_cert_expiry_timestamp_seconds", "sandbox_node_disk_free_bytes"}
	if err := testutil.CollectAndCompare(c, strings.NewReader(want), names...); err != nil {
		t.Error(err)
	}
}
