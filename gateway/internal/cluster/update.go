package cluster

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"golang.org/x/mod/semver"
)

const (
	// 指示から新バージョンでの再接続までの上限
	updateTimeout    = 10 * time.Minute
	updateRetryAfter = time.Hour
	// ダウンロード, 署名検証を含む
	updateRequestTimeout = 5 * time.Minute
)

// 同時に更新するノードは1台
type updater struct {
	mu       sync.Mutex
	node     string
	target   string
	started  time.Time
	failed   map[string]updateFailure
	failures uint64
}

type updateFailure struct {
	version string
	at      time.Time
}

func (u *updater) fail(id string, now time.Time) {
	if u.failed == nil {
		u.failed = map[string]updateFailure{}
	}
	u.failed[id] = updateFailure{version: u.target, at: now}
	u.failures++
	u.node = ""
}

func (c *Cluster) UpdateFailures() uint64 {
	c.upd.mu.Lock()
	defer c.upd.mu.Unlock()
	return c.upd.failures
}

func (c *Cluster) needsUpdate(info NodeInfo) bool {
	gw, nv := "v"+c.version, "v"+info.Version
	return info.SelfUpdate && semver.IsValid(gw) && semver.IsValid(nv) && semver.Compare(nv, gw) < 0
}

// 更新中のノードの再接続時
func (c *Cluster) noteConnected(id string, info NodeInfo) {
	u := &c.upd
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.node != id {
		return
	}
	if info.Version == u.target {
		c.log.Info("node updated", "node", id, "version", info.Version, "elapsed", time.Since(u.started))
		u.node = ""
		return
	}
	c.log.Warn("node reconnected without update", "node", id, "version", info.Version, "want", u.target)
	u.fail(id, time.Now())
}

// 指示の送信時true
func (c *Cluster) maybeUpdate(ctx context.Context, t *tunnel, id string, info NodeInfo) bool {
	return c.reserveUpdate(id, info) && c.requestUpdate(ctx, t, id)
}

// 更新対象として確保時true
func (c *Cluster) reserveUpdate(id string, info NodeInfo) bool {
	if !c.needsUpdate(info) {
		return false
	}
	u := &c.upd
	now := time.Now()
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.node != "" && now.Sub(u.started) > updateTimeout {
		c.log.Warn("node update timed out", "node", u.node, "want", u.target)
		u.fail(u.node, now)
	}
	if f, ok := u.failed[id]; u.node != "" || ok && f.version == c.version && now.Sub(f.at) < updateRetryAfter {
		return false
	}
	u.node, u.target, u.started = id, c.version, now
	c.log.Info("updating node", "node", id, "from", info.Version, "to", c.version)
	return true
}

func (c *Cluster) requestUpdate(ctx context.Context, t *tunnel, id string) bool {
	u := &c.upd
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), updateRequestTimeout)
	defer cancel()
	res, err := c.send(rctx, t, id, http.MethodPost, "/v1/update", map[string]string{"version": c.version})
	if err != nil {
		c.log.Error("node update failed", "node", id, "to", c.version, "err", err)
		u.mu.Lock()
		if u.node == id {
			u.fail(id, time.Now())
		}
		u.mu.Unlock()
		return false
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return true
}

func (c *Cluster) updateIfOutdated(ctx context.Context, id string) {
	c.mu.Lock()
	n, ok := c.nodes[id]
	var t *tunnel
	var info NodeInfo
	if ok && n.info != nil {
		t, info = n.current(), *n.info
	}
	c.mu.Unlock()
	// ヘルスチェックの待機防止
	if t != nil && c.reserveUpdate(id, info) {
		go c.requestUpdate(ctx, t, id)
	}
}
