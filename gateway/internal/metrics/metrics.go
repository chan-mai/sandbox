package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/chan-mai/sandbox/gateway/internal/cluster"
)

type Source interface {
	Nodes() []cluster.NodeView
	UpdateFailures() uint64
}

type Metrics struct {
	reg      *prometheus.Registry
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

func New(src Source) *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		reg: reg,
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "sandbox_http_requests_total",
			Help: "HTTP requests handled by the gateway API.",
		}, []string{"method", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "sandbox_http_request_duration_seconds",
			Help:    "Time until the response headers of a gateway API request are written.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method"}),
	}
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.requests,
		m.duration,
		&nodeCollector{nodes: src},
		prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "sandbox_node_update_failures_total",
			Help: "Failed or timed out orchestrator self updates requested by the gateway.",
		}, func() float64 { return float64(src.UpdateFailures()) }),
	)
	return m
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{})
}

// WebSocket等はヘッダ送信までの時間
func (m *Metrics) Instrument(next http.Handler) http.Handler {
	return promhttp.InstrumentHandlerCounter(m.requests,
		promhttp.InstrumentHandlerTimeToWriteHeader(m.duration, next))
}

var (
	nodeLabels      = []string{"node"}
	nodeUp          = prometheus.NewDesc("sandbox_node_up", "Whether the orchestrator node is connected to the gateway.", nodeLabels, nil)
	nodeInfo        = prometheus.NewDesc("sandbox_node_info", "Orchestrator version of the node.", []string{"node", "version"}, nil)
	nodeCertExpiry  = prometheus.NewDesc("sandbox_node_cert_expiry_timestamp_seconds", "Expiry of the node client certificate in use.", nodeLabels, nil)
	nodeVCPUs       = prometheus.NewDesc("sandbox_node_vcpus", "Host CPUs of the node.", nodeLabels, nil)
	nodeVCPUsAlloc  = prometheus.NewDesc("sandbox_node_vcpus_allocated", "vCPUs allocated to running VMs on the node.", nodeLabels, nil)
	nodeMemory      = prometheus.NewDesc("sandbox_node_memory_bytes", "Memory of the node available to VMs.", nodeLabels, nil)
	nodeMemoryFree  = prometheus.NewDesc("sandbox_node_memory_free_bytes", "Memory of the node not used by VMs.", nodeLabels, nil)
	nodeVMs         = prometheus.NewDesc("sandbox_node_vms", "VMs on the node.", nodeLabels, nil)
	nodeSnapshots   = prometheus.NewDesc("sandbox_node_snapshots", "Snapshots on the node.", nodeLabels, nil)
	nodeDisk        = prometheus.NewDesc("sandbox_node_disk_bytes", "Size of the filesystem holding the orchestrator state directory.", nodeLabels, nil)
	nodeDiskFree    = prometheus.NewDesc("sandbox_node_disk_free_bytes", "Free space of the filesystem holding the orchestrator state directory.", nodeLabels, nil)
	nodeDescriptors = []*prometheus.Desc{nodeUp, nodeInfo, nodeCertExpiry, nodeVCPUs, nodeVCPUsAlloc, nodeMemory, nodeMemoryFree, nodeVMs, nodeSnapshots, nodeDisk, nodeDiskFree}
)

type nodeCollector struct {
	nodes Source
}

func (c *nodeCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range nodeDescriptors {
		ch <- d
	}
}

func (c *nodeCollector) Collect(ch chan<- prometheus.Metric) {
	gauge := func(d *prometheus.Desc, v float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...)
	}
	for _, n := range c.nodes.Nodes() {
		if n.Status != cluster.StatusOnline {
			gauge(nodeUp, 0, n.Name)
			continue
		}
		gauge(nodeUp, 1, n.Name)
		if n.Version != "" {
			gauge(nodeInfo, 1, n.Name, n.Version)
		}
		if n.CertExpiresAt != nil {
			gauge(nodeCertExpiry, float64(n.CertExpiresAt.Unix()), n.Name)
		}
		cp := n.Capacity
		if cp == nil {
			continue
		}
		gauge(nodeVCPUs, float64(cp.VCPUs), n.Name)
		gauge(nodeVCPUsAlloc, float64(cp.VCPUsAllocated), n.Name)
		gauge(nodeMemory, float64(cp.MemoryMiB)*(1<<20), n.Name)
		gauge(nodeMemoryFree, float64(cp.MemoryFreeMiB)*(1<<20), n.Name)
		gauge(nodeVMs, float64(cp.VMs), n.Name)
		gauge(nodeSnapshots, float64(cp.Snapshots), n.Name)
		if cp.DiskBytes > 0 {
			gauge(nodeDisk, float64(cp.DiskBytes), n.Name)
			gauge(nodeDiskFree, float64(cp.DiskFreeBytes), n.Name)
		}
	}
}
