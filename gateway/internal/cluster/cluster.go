package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/chan-mai/sandbox/gateway/internal/apierr"
	"github.com/chan-mai/sandbox/gateway/internal/pki"
)

const (
	healthInterval = 10 * time.Second
	healthTimeout  = 5 * time.Second
	// healthIntervalの倍数
	syncEvery = 3
)

// orchestratorの応答のエラー
type StatusError struct {
	Code       int
	Message    string
	RetryAfter string
}

func (e *StatusError) Error() string { return e.Message }

type indexEntry struct {
	node  string
	owner string
}

type node struct {
	Node
	tunnels  []*tunnel
	info     *NodeInfo
	lastSeen time.Time
}

func (n *node) current() *tunnel {
	for i := len(n.tunnels) - 1; i >= 0; i-- {
		if n.tunnels[i].cc.Err() == nil {
			return n.tunnels[i]
		}
	}
	return nil
}

type Cluster struct {
	ca       *pki.CA
	egressCA *pki.CA
	st       *store
	egress   *egressStore
	policies *policyStore
	log      *slog.Logger
	// 参加コマンドに表示する接続先
	advertise string
	// 空またはdevでノード更新なし
	version string
	upd     updater

	mu    sync.Mutex
	nodes map[string]*node
	vms   map[string]indexEntry
	snaps map[string]indexEntry
}

type Options struct {
	CA       *pki.CA
	EgressCA *pki.CA
	// nodes.json
	StorePath string
	// egress.json
	EgressPath string
	// egress-policies.json
	PoliciesPath string
	// 参加コマンドに表示する接続先
	Advertise string
	// orchestratorの更新先
	Version string
}

func Open(o Options, log *slog.Logger) (*Cluster, error) {
	st, err := openStore(o.StorePath)
	if err != nil {
		return nil, err
	}
	eg, err := openEgressStore(o.EgressPath)
	if err != nil {
		return nil, err
	}
	pol, err := openPolicyStore(o.PoliciesPath)
	if err != nil {
		return nil, err
	}
	c := &Cluster{ca: o.CA, egressCA: o.EgressCA, st: st, egress: eg, policies: pol, log: log, advertise: o.Advertise, version: o.Version, nodes: map[string]*node{}, vms: map[string]indexEntry{}, snaps: map[string]indexEntry{}}
	for _, n := range st.nodes() {
		c.nodes[n.ID] = &node{Node: n}
	}
	return c, nil
}

func (c *Cluster) Run(ctx context.Context) {
	t := time.NewTicker(healthInterval)
	defer t.Stop()
	for i := 1; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c.checkNodes(ctx, i%syncEvery == 0)
	}
}

func (c *Cluster) connectedIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var ids []string
	for id, n := range c.nodes {
		if n.current() != nil {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func (c *Cluster) checkNodes(ctx context.Context, withIndex bool) {
	var wg sync.WaitGroup
	for _, id := range c.connectedIDs() {
		wg.Go(func() {
			cctx, cancel := context.WithTimeout(ctx, healthTimeout)
			defer cancel()
			if err := c.refreshInfo(cctx, id); err != nil {
				c.log.Warn("node health check failed", "node", id, "err", err)
				return
			}
			c.updateIfOutdated(ctx, id)
			if withIndex {
				c.syncIndex(ctx, id)
			}
		})
	}
	wg.Wait()
}

func (c *Cluster) fetchInfo(ctx context.Context, t *tunnel, id string) (NodeInfo, error) {
	var info NodeInfo
	res, err := c.send(ctx, t, id, http.MethodGet, "/v1/node", nil)
	if err != nil {
		return info, err
	}
	defer res.Body.Close()
	err = json.NewDecoder(res.Body).Decode(&info)
	return info, err
}

func (c *Cluster) refreshInfo(ctx context.Context, id string) error {
	var info NodeInfo
	if err := c.call(ctx, id, http.MethodGet, "/v1/node", nil, &info); err != nil {
		return err
	}
	c.mu.Lock()
	if n, ok := c.nodes[id]; ok {
		n.info = &info
		n.lastSeen = time.Now()
	}
	c.mu.Unlock()
	return nil
}

// ノードのVM, スナップショット一覧で索引を置換
func (c *Cluster) syncIndex(ctx context.Context, id string) bool {
	var vms []VM
	var snaps []Snapshot
	if err := c.call(ctx, id, http.MethodGet, "/v1/vms", nil, &vms); err != nil {
		c.log.Warn("sync vms failed", "node", id, "err", err)
		return false
	}
	if err := c.call(ctx, id, http.MethodGet, "/v1/snapshots", nil, &snaps); err != nil {
		c.log.Warn("sync snapshots failed", "node", id, "err", err)
		return false
	}
	alive := map[string]bool{}
	for _, v := range vms {
		alive[v.ID] = true
	}
	if err := c.egress.prune(id, alive); err != nil {
		c.log.Error("prune egress policies", "node", id, "err", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.vms {
		if e.node == id {
			delete(c.vms, k)
		}
	}
	for k, e := range c.snaps {
		if e.node == id {
			delete(c.snaps, k)
		}
	}
	for _, v := range vms {
		c.vms[v.ID] = indexEntry{node: id, owner: v.Owner}
	}
	for _, s := range snaps {
		c.snaps[s.ID] = indexEntry{node: id, owner: s.Owner}
	}
	return true
}

func (c *Cluster) tunnelOf(id string) (*tunnel, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, ok := c.nodes[id]
	if !ok {
		return nil, "", fmt.Errorf("node %s is not registered: %w", id, apierr.ErrNotFound)
	}
	t := n.current()
	if t == nil {
		return nil, n.Name, fmt.Errorf("node %s is offline: %w", n.Name, apierr.ErrUnavailable)
	}
	return t, n.Name, nil
}

func (c *Cluster) nodeName(id string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n, ok := c.nodes[id]; ok {
		return n.Name
	}
	return id
}

// 4xx, 5xxは*StatusError
func (c *Cluster) request(ctx context.Context, id, method, path string, body any) (*http.Response, error) {
	t, _, err := c.tunnelOf(id)
	if err != nil {
		return nil, err
	}
	return c.send(ctx, t, id, method, path, body)
}

func (c *Cluster) send(ctx context.Context, t *tunnel, id, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+id+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := t.cc.RoundTrip(req)
	if err != nil {
		if ctx.Err() == nil {
			c.log.Warn("node request failed", "node", id, "path", path, "err", err)
		}
		return nil, fmt.Errorf("node %s: %w: %w", c.nodeName(id), err, apierr.ErrUnavailable)
	}
	if res.StatusCode >= 400 {
		defer res.Body.Close()
		var e struct {
			Error string `json:"error"`
		}
		json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&e)
		if e.Error == "" {
			e.Error = res.Status
		}
		return nil, &StatusError{Code: res.StatusCode, Message: e.Error, RetryAfter: res.Header.Get("Retry-After")}
	}
	return res, nil
}

func (c *Cluster) call(ctx context.Context, id, method, path string, body, out any) error {
	res, err := c.request(ctx, id, method, path, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil {
		io.Copy(io.Discard, res.Body)
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func withQuery(path string, q url.Values) string {
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

func (c *Cluster) lookup(index map[string]indexEntry, id string) (indexEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := index[id]
	return e, ok
}

func (c *Cluster) setVM(v *VM, id string) {
	v.Node = c.nodeName(id)
	v.EgressPolicy = c.egress.policyIDOf(v.ID)
	c.mu.Lock()
	c.vms[v.ID] = indexEntry{node: id, owner: v.Owner}
	c.mu.Unlock()
}

func (c *Cluster) setSnapshot(s *Snapshot, id string) {
	s.Node = c.nodeName(id)
	c.mu.Lock()
	c.snaps[s.ID] = indexEntry{node: id, owner: s.Owner}
	c.mu.Unlock()
}

// 接続中の全ノードへ並行要求, 失敗したノードは除外
func collect[T any](ctx context.Context, c *Cluster, path string, set func(*T, string)) []T {
	ids := c.connectedIDs()
	parts := make([][]T, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Go(func() {
			var items []T
			if err := c.call(ctx, id, http.MethodGet, path, nil, &items); err != nil {
				c.log.Warn("list from node failed", "node", id, "path", path, "err", err)
				return
			}
			for j := range items {
				set(&items[j], id)
			}
			parts[i] = items
		})
	}
	wg.Wait()
	return slices.Concat(parts...)
}

func (c *Cluster) ListVMs(ctx context.Context) []VM {
	out := collect(ctx, c, "/v1/vms", c.setVM)
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (c *Cluster) ListSnapshots(ctx context.Context) []Snapshot {
	out := collect(ctx, c, "/v1/snapshots", c.setSnapshot)
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (c *Cluster) Images(ctx context.Context) []map[string]any {
	return collect(ctx, c, "/v1/images", func(m *map[string]any, id string) { (*m)["node"] = c.nodeName(id) })
}

func (c *Cluster) vmNode(id string) (string, error) {
	e, ok := c.lookup(c.vms, id)
	if !ok {
		return "", apierr.ErrNotFound
	}
	return e.node, nil
}

// probe: ゲストのサービス起動確認
func (c *Cluster) GetVM(ctx context.Context, id string, probe bool) (VM, error) {
	nid, err := c.vmNode(id)
	if err != nil {
		return VM{}, err
	}
	var v VM
	path := "/v1/vms/" + url.PathEscape(id)
	if !probe {
		path += "?probe=false"
	}
	if err := c.call(ctx, nid, http.MethodGet, path, nil, &v); err != nil {
		return VM{}, c.forgetIfGone(c.vms, id, err)
	}
	c.setVM(&v, nid)
	return v, nil
}

// orchestrator側で削除済みの場合は索引から除外
func (c *Cluster) forgetIfGone(index map[string]indexEntry, id string, err error) error {
	var se *StatusError
	if errors.As(err, &se) && se.Code == http.StatusNotFound {
		c.mu.Lock()
		delete(index, id)
		c.mu.Unlock()
		return apierr.ErrNotFound
	}
	return err
}

func (c *Cluster) VMAction(ctx context.Context, id, action string, q url.Values) (VM, error) {
	nid, err := c.vmNode(id)
	if err != nil {
		return VM{}, err
	}
	var v VM
	if err := c.call(ctx, nid, http.MethodPost, withQuery("/v1/vms/"+url.PathEscape(id)+"/"+action, q), nil, &v); err != nil {
		return VM{}, c.forgetIfGone(c.vms, id, err)
	}
	c.setVM(&v, nid)
	return v, nil
}

func (c *Cluster) RenameVM(ctx context.Context, id, name string) (VM, error) {
	nid, err := c.vmNode(id)
	if err != nil {
		return VM{}, err
	}
	var v VM
	if err := c.call(ctx, nid, http.MethodPatch, "/v1/vms/"+url.PathEscape(id), map[string]string{"name": name}, &v); err != nil {
		return VM{}, c.forgetIfGone(c.vms, id, err)
	}
	c.setVM(&v, nid)
	return v, nil
}

func (c *Cluster) UpdateEnv(ctx context.Context, id string, env map[string]*string, replace bool) (VM, error) {
	nid, err := c.vmNode(id)
	if err != nil {
		return VM{}, err
	}
	method := http.MethodPatch
	if replace {
		method = http.MethodPut
	}
	var v VM
	if err := c.call(ctx, nid, method, "/v1/vms/"+url.PathEscape(id)+"/env", map[string]any{"env": env}, &v); err != nil {
		return VM{}, c.forgetIfGone(c.vms, id, err)
	}
	c.setVM(&v, nid)
	return v, nil
}

func (c *Cluster) DeleteVM(ctx context.Context, id string) error {
	nid, err := c.vmNode(id)
	if err != nil {
		return err
	}
	if err := c.call(ctx, nid, http.MethodDelete, "/v1/vms/"+url.PathEscape(id), nil, nil); err != nil {
		err = c.forgetIfGone(c.vms, id, err)
		if errors.Is(err, apierr.ErrNotFound) {
			c.forgetEgress(id)
		}
		return err
	}
	c.mu.Lock()
	delete(c.vms, id)
	c.mu.Unlock()
	c.forgetEgress(id)
	return nil
}

func (c *Cluster) newID(prefix string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		id := prefix + "-" + randomHex(4)
		_, vm := c.vms[id]
		_, snap := c.snaps[id]
		if !vm && !snap {
			return id
		}
	}
}

// 空きメモリの多い順, shape不許可のノードは除外
func (c *Cluster) candidates(req CreateRequest) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	type cand struct {
		id   string
		free int
	}
	var out []cand
	for id, n := range c.nodes {
		if n.current() == nil {
			continue
		}
		if n.info == nil {
			out = append(out, cand{id, -1})
			continue
		}
		shapes := n.info.Capacity.Shapes
		if len(shapes) == 0 {
			continue
		}
		want := shapes[0]
		if req.VCPUs != nil {
			want.VCPUs = *req.VCPUs
		}
		if req.MemoryMiB != nil {
			want.MemoryMiB = *req.MemoryMiB
		}
		if !slices.Contains(shapes, want) {
			continue
		}
		out = append(out, cand{id, n.info.Capacity.MemoryFreeMiB})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].free != out[j].free {
			return out[i].free > out[j].free
		}
		return out[i].id < out[j].id
	})
	ids := make([]string, len(out))
	for i, o := range out {
		ids[i] = o.id
	}
	return ids
}

// 容量不足の503は次の候補へ
func (c *Cluster) CreateVM(ctx context.Context, req CreateRequest, q url.Values) (VM, error) {
	if err := c.resolveCreate(&req); err != nil {
		return VM{}, err
	}
	ids := c.candidates(req)
	if len(ids) == 0 {
		return VM{}, fmt.Errorf("no online node allows shape vcpus=%s memory_mib=%s: %w", optInt(req.VCPUs), optInt(req.MemoryMiB), apierr.ErrNoCapacity)
	}
	var last error
	for _, nid := range ids {
		req.ID = c.newID("vm")
		if err := c.beginCreate(req.ID, nid, req.EgressPolicy, req.Egress); err != nil {
			return VM{}, err
		}
		var v VM
		err := c.call(ctx, nid, http.MethodPost, withQuery("/v1/vms", q), req, &v)
		c.endCreate(req.ID, req.Egress, err == nil)
		if err == nil {
			c.setVM(&v, nid)
			go c.refreshInfo(context.WithoutCancel(ctx), nid)
			return v, nil
		}
		var se *StatusError
		if !errors.As(err, &se) || se.Code != http.StatusServiceUnavailable || se.RetryAfter != "" {
			return VM{}, err
		}
		c.log.Info("node has no capacity, trying next", "node", nid, "err", err)
		last = err
	}
	return VM{}, last
}

func optInt(v *int) string {
	if v == nil {
		return "default"
	}
	return strconv.Itoa(*v)
}

func (c *Cluster) snapNode(id string) (string, error) {
	e, ok := c.lookup(c.snaps, id)
	if !ok {
		return "", apierr.ErrNotFound
	}
	return e.node, nil
}

func (c *Cluster) Restore(ctx context.Context, snapID string, req CreateRequest, q url.Values) (VM, error) {
	nid, err := c.snapNode(snapID)
	if err != nil {
		return VM{}, err
	}
	if err := c.resolveCreate(&req); err != nil {
		return VM{}, err
	}
	req.ID = c.newID("vm")
	if err := c.beginCreate(req.ID, nid, req.EgressPolicy, req.Egress); err != nil {
		return VM{}, err
	}
	var v VM
	err = c.call(ctx, nid, http.MethodPost, withQuery("/v1/snapshots/"+url.PathEscape(snapID)+"/restore", q), req, &v)
	c.endCreate(req.ID, req.Egress, err == nil)
	if err != nil {
		return VM{}, c.forgetIfGone(c.snaps, snapID, err)
	}
	c.setVM(&v, nid)
	return v, nil
}

func (c *Cluster) CreateSnapshot(ctx context.Context, vmID string) (Snapshot, error) {
	nid, err := c.vmNode(vmID)
	if err != nil {
		return Snapshot{}, err
	}
	var s Snapshot
	body := map[string]string{"id": c.newID("snap")}
	if err := c.call(ctx, nid, http.MethodPost, "/v1/vms/"+url.PathEscape(vmID)+"/snapshots", body, &s); err != nil {
		return Snapshot{}, c.forgetIfGone(c.vms, vmID, err)
	}
	c.setSnapshot(&s, nid)
	return s, nil
}

func (c *Cluster) GetSnapshot(ctx context.Context, id string) (Snapshot, error) {
	nid, err := c.snapNode(id)
	if err != nil {
		return Snapshot{}, err
	}
	var s Snapshot
	if err := c.call(ctx, nid, http.MethodGet, "/v1/snapshots/"+url.PathEscape(id), nil, &s); err != nil {
		return Snapshot{}, c.forgetIfGone(c.snaps, id, err)
	}
	c.setSnapshot(&s, nid)
	return s, nil
}

func (c *Cluster) DeleteSnapshot(ctx context.Context, id string) error {
	nid, err := c.snapNode(id)
	if err != nil {
		return err
	}
	if err := c.call(ctx, nid, http.MethodDelete, "/v1/snapshots/"+url.PathEscape(id), nil, nil); err != nil {
		return c.forgetIfGone(c.snaps, id, err)
	}
	c.mu.Lock()
	delete(c.snaps, id)
	c.mu.Unlock()
	return nil
}

// 未接続ノード分も索引の最終値で判定
func (c *Cluster) HasOwner(owner string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.vms {
		if e.owner == owner {
			return true
		}
	}
	for _, e := range c.snaps {
		if e.owner == owner {
			return true
		}
	}
	return c.hasPolicyOwner(owner)
}

// 未接続ノードがある場合は不可, 失敗時は変更済みノードを復元
func (c *Cluster) RenameOwner(ctx context.Context, from, to string) error {
	c.mu.Lock()
	var ids []string
	for id, n := range c.nodes {
		if n.current() == nil {
			c.mu.Unlock()
			return fmt.Errorf("node %s is offline, retry when all nodes are online: %w", n.Name, apierr.ErrUnavailable)
		}
		ids = append(ids, id)
	}
	c.mu.Unlock()
	sort.Strings(ids)
	var done []string
	for _, id := range ids {
		if err := c.call(ctx, id, http.MethodPost, "/v1/owners/rename", map[string]string{"from": from, "to": to}, nil); err != nil {
			for _, d := range done {
				if rerr := c.call(context.WithoutCancel(ctx), d, http.MethodPost, "/v1/owners/rename", map[string]string{"from": to, "to": from}, nil); rerr != nil {
					c.log.Error("restore owner failed", "node", d, "err", rerr)
				}
			}
			return err
		}
		done = append(done, id)
	}
	if err := c.renamePolicyOwner(from, to); err != nil {
		c.log.Error("rename egress policy owner failed", "from", from, "to", to, "err", err)
	}
	c.mu.Lock()
	for _, index := range []map[string]indexEntry{c.vms, c.snaps} {
		for k, e := range index {
			if e.owner == from {
				e.owner = to
				index[k] = e
			}
		}
	}
	c.mu.Unlock()
	return nil
}

// 未接続ノードがある場合は不可, 失敗時は再実行で残りを削除
func (c *Cluster) DeleteOwner(ctx context.Context, owner string) error {
	if owner == "" {
		return fmt.Errorf("owner is required: %w", apierr.ErrInvalid)
	}
	c.mu.Lock()
	var ids []string
	for id, n := range c.nodes {
		if n.current() == nil {
			c.mu.Unlock()
			return fmt.Errorf("node %s is offline, retry when all nodes are online: %w", n.Name, apierr.ErrUnavailable)
		}
		ids = append(ids, id)
	}
	c.mu.Unlock()
	sort.Strings(ids)
	var errs []error
	for _, id := range ids {
		if err := c.call(ctx, id, http.MethodPost, "/v1/owners/delete", map[string]string{"owner": owner}, nil); err != nil {
			errs = append(errs, err)
			continue
		}
		var gone []string
		c.mu.Lock()
		for k, e := range c.vms {
			if e.node == id && e.owner == owner {
				delete(c.vms, k)
				gone = append(gone, k)
			}
		}
		for k, e := range c.snaps {
			if e.node == id && e.owner == owner {
				delete(c.snaps, k)
			}
		}
		c.mu.Unlock()
		for _, vmID := range gone {
			c.forgetEgress(vmID)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return c.deletePolicyOwner(owner)
}

// VMのvsockポートまたはゲストのTCPポートへのTCPトンネル
func (c *Cluster) DialVM(ctx context.Context, vmID, transport string, port int) (net.Conn, error) {
	nid, err := c.vmNode(vmID)
	if err != nil {
		return nil, err
	}
	t, _, err := c.tunnelOf(nid)
	if err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	authority := net.JoinHostPort(vmID, strconv.Itoa(port))
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodConnect, "https://"+authority, pr)
	if err != nil {
		return nil, err
	}
	req.Host = authority
	req.Header.Set(DialHeader, transport)
	type result struct {
		res *http.Response
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := t.cc.RoundTrip(req)
		done <- result{res, err}
	}()
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		pw.CloseWithError(ctx.Err())
		go func() {
			if r := <-done; r.res != nil {
				r.res.Body.Close()
			}
		}()
		return nil, ctx.Err()
	}
	if r.err != nil {
		pw.Close()
		return nil, fmt.Errorf("node %s: %w: %w", c.nodeName(nid), r.err, apierr.ErrUnavailable)
	}
	if r.res.StatusCode != http.StatusOK {
		pw.Close()
		defer r.res.Body.Close()
		var e struct {
			Error string `json:"error"`
		}
		json.NewDecoder(io.LimitReader(r.res.Body, 1<<16)).Decode(&e)
		if e.Error == "" {
			e.Error = r.res.Status
		}
		return nil, &StatusError{Code: r.res.StatusCode, Message: e.Error, RetryAfter: r.res.Header.Get("Retry-After")}
	}
	return &streamConn{body: r.res.Body, w: pw}, nil
}

// CONNECTの接続方式指定
const DialHeader = "Sandbox-Dial"

type streamConn struct {
	body io.ReadCloser
	w    *io.PipeWriter
	once sync.Once
}

func (s *streamConn) Read(p []byte) (int, error)  { return s.body.Read(p) }
func (s *streamConn) Write(p []byte) (int, error) { return s.w.Write(p) }
func (s *streamConn) Close() error {
	s.once.Do(func() {
		s.w.Close()
		s.body.Close()
	})
	return nil
}
func (s *streamConn) LocalAddr() net.Addr              { return tunnelAddr{} }
func (s *streamConn) RemoteAddr() net.Addr             { return tunnelAddr{} }
func (s *streamConn) SetDeadline(time.Time) error      { return nil }
func (s *streamConn) SetReadDeadline(time.Time) error  { return nil }
func (s *streamConn) SetWriteDeadline(time.Time) error { return nil }

type tunnelAddr struct{}

func (tunnelAddr) Network() string { return "tunnel" }
func (tunnelAddr) String() string  { return "tunnel" }
