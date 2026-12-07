package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"
)

// クレデンシャルを平文で保持, 0600
type egressEntry struct {
	Node string `json:"node"`
	// 保存済みポリシ, プリセットのID, 空は直接指定
	PolicyID  string          `json:"policy_id,omitempty"`
	Policy    json.RawMessage `json:"policy"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type egressStore struct {
	path string
	mu   sync.Mutex
	data map[string]egressEntry
	// 作成要求の処理中, 索引同期での削除対象外
	pending map[string]bool
}

func openEgressStore(path string) (*egressStore, error) {
	s := &egressStore{path: path, data: map[string]egressEntry{}, pending: map[string]bool{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.data); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// 呼び出し側でmu取得済み
func (s *egressStore) save() error {
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *egressStore) get(vmID string) (egressEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.data[vmID]
	return e, ok
}

// policy未指定時は削除
func (s *egressStore) set(vmID, node, policyID string, policy json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if isNull(policy) {
		if _, ok := s.data[vmID]; !ok {
			return nil
		}
		delete(s.data, vmID)
	} else {
		s.data[vmID] = egressEntry{Node: node, PolicyID: policyID, Policy: policy, UpdatedAt: time.Now().UTC()}
	}
	return s.save()
}

func (s *egressStore) restore(vmID string, old egressEntry, existed bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existed {
		s.data[vmID] = old
	} else {
		delete(s.data, vmID)
	}
	return s.save()
}

func (s *egressStore) setPending(vmID string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on {
		s.pending[vmID] = true
	} else {
		delete(s.pending, vmID)
	}
}

func (s *egressStore) prune(node string, alive map[string]bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for id, e := range s.data {
		if e.Node == node && !alive[id] && !s.pending[id] {
			delete(s.data, id)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.save()
}

func (s *egressStore) ofNode(node string) map[string]json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]json.RawMessage{}
	for id, e := range s.data {
		if e.Node == node {
			out[id] = e.Policy
		}
	}
	return out
}

func (s *egressStore) attachedTo(policyID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for id, e := range s.data {
		if e.PolicyID == policyID {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// 未登録はDeny all
func (s *egressStore) policyIDOf(vmID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.data[vmID]
	switch {
	case !ok:
		return PresetDenyAll
	case e.PolicyID == "":
		return PolicyCustom
	}
	return e.PolicyID
}

func isNull(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || bytes.Equal(t, []byte("null"))
}

// 作成要求の送信前に保存, 失敗時は削除
func (c *Cluster) beginCreate(vmID, node, policyID string, policy json.RawMessage) error {
	if isNull(policy) {
		return nil
	}
	c.egress.setPending(vmID, true)
	if err := c.egress.set(vmID, node, policyID, policy); err != nil {
		c.egress.setPending(vmID, false)
		return err
	}
	return nil
}

func (c *Cluster) endCreate(vmID string, policy json.RawMessage, ok bool) {
	if isNull(policy) {
		return
	}
	if !ok {
		if err := c.egress.set(vmID, "", "", nil); err != nil {
			c.log.Error("delete egress policy", "vm", vmID, "err", err)
		}
	}
	c.egress.setPending(vmID, false)
}

func (c *Cluster) UpdateEgress(ctx context.Context, vmID string, policy json.RawMessage) error {
	return c.updateEgress(ctx, vmID, "", policy)
}

// 送信失敗時は保存内容を戻す
func (c *Cluster) updateEgress(ctx context.Context, vmID, policyID string, policy json.RawMessage) error {
	nid, err := c.vmNode(vmID)
	if err != nil {
		return err
	}
	old, existed := c.egress.get(vmID)
	if err := c.egress.set(vmID, nid, policyID, policy); err != nil {
		return err
	}
	if isNull(policy) {
		policy = json.RawMessage("null")
	}
	if err := c.call(ctx, nid, http.MethodPut, "/v1/vms/"+url.PathEscape(vmID)+"/egress", policy, nil); err != nil {
		if rerr := c.egress.restore(vmID, old, existed); rerr != nil {
			c.log.Error("restore egress policy", "vm", vmID, "err", rerr)
		}
		return c.forgetIfGone(c.vms, vmID, err)
	}
	return nil
}

func (c *Cluster) EgressLogs(ctx context.Context, vmID string, limit int) ([]json.RawMessage, error) {
	nid, err := c.vmNode(vmID)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out []json.RawMessage
	if err := c.call(ctx, nid, http.MethodGet, withQuery("/v1/vms/"+url.PathEscape(vmID)+"/egress/logs", q), nil, &out); err != nil {
		return nil, c.forgetIfGone(c.vms, vmID, err)
	}
	return out, nil
}

// ノード接続時, 中間CAの発行とポリシの再送
func (c *Cluster) syncEgress(ctx context.Context, id string) {
	if err := c.sendEgressCA(ctx, id); err != nil {
		c.log.Warn("send egress ca", "node", id, "err", err)
	}
	for vmID, policy := range c.egress.ofNode(id) {
		if err := c.call(ctx, id, http.MethodPut, "/v1/vms/"+url.PathEscape(vmID)+"/egress", policy, nil); err != nil {
			c.log.Warn("resend egress policy", "node", id, "vm", vmID, "err", err)
		}
	}
}

func (c *Cluster) sendEgressCA(ctx context.Context, id string) error {
	if c.egressCA == nil {
		return nil
	}
	var csr struct {
		CSR string `json:"csr"`
	}
	if err := c.call(ctx, id, http.MethodGet, "/v1/egress/csr", nil, &csr); err != nil {
		return err
	}
	cert, err := c.egressCA.SignIntermediate([]byte(csr.CSR), id, time.Now())
	if err != nil {
		return err
	}
	body := map[string]string{"cert": string(cert), "root": string(c.egressCA.PEM())}
	if err := c.call(ctx, id, http.MethodPut, "/v1/egress/ca", body, nil); err != nil {
		return err
	}
	return nil
}

func (c *Cluster) forgetEgress(vmID string) {
	if err := c.egress.set(vmID, "", "", nil); err != nil {
		c.log.Error("delete egress policy", "vm", vmID, "err", err)
	}
}
