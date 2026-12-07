package sandbox

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	idlePollInterval = 30 * time.Second
	// 全vCPU合計に対する比率, アイドル時約5%
	idleCPUThreshold = 0.2
	// vethの送受信合計B/s
	idleNetThreshold = 10 << 10
	activityTimeout  = 5 * time.Second
)

type activity struct {
	conns      int
	lastActive time.Time
	sample     *activitySample
}

type activitySample struct {
	pid      int
	at       time.Time
	cpuBusy  uint64
	cpuTotal uint64
	netBytes uint64
}

// ゲストエージェントのGET /activity
type guestActivity struct {
	Jobs []struct {
		PID     int    `json:"pid"`
		Command string `json:"command"`
	} `json:"jobs"`
	IdleInhibitors []struct {
		Who string `json:"who"`
		Why string `json:"why"`
	} `json:"idle_inhibitors"`
	CPU struct {
		Busy  uint64 `json:"busy"`
		Total uint64 `json:"total"`
	} `json:"cpu"`
}

// 呼び出し側でactMu取得済み
func (m *Manager) act(id string) *activity {
	a, ok := m.activity[id]
	if !ok {
		a = &activity{lastActive: time.Now()}
		m.activity[id] = a
	}
	return a
}

func (m *Manager) touch(id string) {
	m.actMu.Lock()
	m.act(id).lastActive = time.Now()
	m.actMu.Unlock()
}

func (m *Manager) lastActive(id string) *time.Time {
	m.actMu.Lock()
	defer m.actMu.Unlock()
	a, ok := m.activity[id]
	if !ok {
		return nil
	}
	t := a.lastActive.UTC()
	return &t
}

// 返却関数で接続終了を通知
func (m *Manager) TrackConnection(id string) (func(), error) {
	if _, err := m.entry(id); err != nil {
		return nil, err
	}
	m.actMu.Lock()
	a := m.act(id)
	a.conns++
	a.lastActive = time.Now()
	m.actMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			m.actMu.Lock()
			a.conns--
			a.lastActive = time.Now()
			m.actMu.Unlock()
		})
	}, nil
}

func (m *Manager) idleLoop() {
	t := time.NewTicker(idlePollInterval)
	defer t.Stop()
	for range t.C {
		m.checkIdle(context.Background())
	}
}

func (m *Manager) checkIdle(ctx context.Context) {
	m.mu.Lock()
	entries := make([]*vmEntry, 0, len(m.vms))
	for _, e := range m.vms {
		if !e.vm.BaseBuilder {
			entries = append(entries, e)
		}
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, e := range entries {
		wg.Go(func() {
			e.mu.Lock()
			running := m.state(ctx, e) == StateRunning && m.idleTimeoutOf(e.vm) > 0
			pid := e.vm.PID
			e.mu.Unlock()
			if !running {
				return
			}
			if reason := m.busyReason(ctx, e, pid); reason != "" {
				m.log.Debug("vm busy", "vm", e.vm.ID, "reason", reason)
				m.touch(e.vm.ID)
				return
			}
			m.hibernateIfIdle(ctx, e)
		})
	}
	wg.Wait()
}

// 空文字はアイドル
func (m *Manager) busyReason(ctx context.Context, e *vmEntry, pid int) string {
	m.actMu.Lock()
	a := m.act(e.vm.ID)
	conns, prev := a.conns, a.sample
	a.sample = nil
	m.actMu.Unlock()
	if conns > 0 {
		return fmt.Sprintf("%d gateway connections", conns)
	}

	actx, cancel := context.WithTimeout(ctx, activityTimeout)
	defer cancel()
	var ga guestActivity
	if err := doJSON(actx, filepath.Join(e.dir, vsockSocket), AgentPort, http.MethodGet, "/activity", nil, &ga); err != nil {
		return "guest agent unavailable: " + err.Error()
	}
	cur := &activitySample{pid: pid, at: time.Now(), cpuBusy: ga.CPU.Busy, cpuTotal: ga.CPU.Total}
	if gen, err := m.genOf(e.vm.Image); err == nil && gen.img.Network != nil {
		n, err := vethBytes(hostVethName(e.vm.ID))
		if err != nil {
			return "read network counters: " + err.Error()
		}
		cur.netBytes = n
	}
	m.actMu.Lock()
	a.sample = cur
	m.actMu.Unlock()

	if len(ga.Jobs) > 0 {
		return fmt.Sprintf("%d agent jobs, first %q", len(ga.Jobs), ga.Jobs[0].Command)
	}
	if len(ga.IdleInhibitors) > 0 {
		return fmt.Sprintf("idle inhibitor by %s: %s", ga.IdleInhibitors[0].Who, ga.IdleInhibitors[0].Why)
	}
	return compareSamples(prev, cur)
}

// 前回値なし, 再起動後はbusy扱い
func compareSamples(prev, cur *activitySample) string {
	if prev == nil || prev.pid != cur.pid || cur.cpuTotal <= prev.cpuTotal || cur.cpuBusy < prev.cpuBusy || cur.netBytes < prev.netBytes {
		return "no previous sample"
	}
	if cpu := float64(cur.cpuBusy-prev.cpuBusy) / float64(cur.cpuTotal-prev.cpuTotal); cpu > idleCPUThreshold {
		return fmt.Sprintf("cpu %.0f%%", cpu*100)
	}
	if secs := cur.at.Sub(prev.at).Seconds(); secs > 0 {
		if rate := float64(cur.netBytes-prev.netBytes) / secs; rate > idleNetThreshold {
			return fmt.Sprintf("network %.0f B/s", rate)
		}
	}
	return ""
}

func vethBytes(name string) (uint64, error) {
	var total uint64
	for _, f := range []string{"rx_bytes", "tx_bytes"} {
		data, err := os.ReadFile(filepath.Join("/sys/class/net", name, "statistics", f))
		if err != nil {
			return 0, err
		}
		n, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
		if err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

// 判定後に開始した接続, 起動の再確認
func (m *Manager) hibernateIfIdle(ctx context.Context, e *vmEntry) {
	e.mu.Lock()
	defer e.mu.Unlock()
	m.actMu.Lock()
	a := m.act(e.vm.ID)
	idleSince := a.lastActive
	timeout := m.idleTimeoutOf(e.vm)
	busy := timeout <= 0 || a.conns > 0 || time.Since(idleSince) < timeout
	m.actMu.Unlock()
	if busy || e.deleted || m.state(ctx, e) != StateRunning {
		return
	}
	m.log.Info("auto hibernating idle vm", "vm", e.vm.ID, "idle_since", idleSince)
	if err := m.hibernate(ctx, e); err != nil {
		m.log.Error("auto hibernate", "vm", e.vm.ID, "err", err)
	}
}
