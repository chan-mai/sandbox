package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chan-mai/sandbox/gateway/internal/apierr"
)

// 全ユーザ共通, 編集不可
const (
	PresetDenyAll  = "deny-all"
	PresetAllowWeb = "allow-web"
	// egress指定で直接設定したポリシ
	PolicyCustom = "custom"
)

type presetPolicy struct {
	name   string
	policy json.RawMessage
}

var presets = map[string]presetPolicy{
	PresetDenyAll:  {name: "Deny all", policy: json.RawMessage("null")},
	PresetAllowWeb: {name: "Allow HTTP(S) only", policy: json.RawMessage(`{"rules":[{"host":"*"}]}`)},
}

var presetOrder = []string{PresetDenyAll, PresetAllowWeb}

// API応答, クレデンシャルの値は除外
type EgressPolicy struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Owner     string          `json:"owner,omitempty"`
	Preset    bool            `json:"preset,omitempty"`
	Policy    json.RawMessage `json:"policy"`
	VMs       []string        `json:"vms"`
	CreatedAt *time.Time      `json:"created_at,omitempty"`
	UpdatedAt *time.Time      `json:"updated_at,omitempty"`
}

// クレデンシャルを平文で保持, 0600
type savedPolicy struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Owner     string          `json:"owner"`
	Policy    json.RawMessage `json:"policy"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type policyStore struct {
	path string
	mu   sync.Mutex
	data map[string]savedPolicy
}

func openPolicyStore(path string) (*policyStore, error) {
	s := &policyStore{path: path, data: map[string]savedPolicy{}}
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
func (s *policyStore) save() error {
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

// 検証はorchestrator
type policyDoc struct {
	Rules       json.RawMessage          `json:"rules"`
	Credentials map[string]credentialDoc `json:"credentials,omitempty"`
}

type credentialDoc struct {
	Header string `json:"header"`
	Value  string `json:"value,omitempty"`
}

func decodePolicy(raw json.RawMessage) (policyDoc, error) {
	var d policyDoc
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return d, fmt.Errorf("policy must be a JSON object: %w", apierr.ErrInvalid)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return d, fmt.Errorf("invalid egress policy: %v: %w", err, apierr.ErrInvalid)
	}
	return d, nil
}

func redact(raw json.RawMessage) json.RawMessage {
	d, err := decodePolicy(raw)
	if err != nil {
		return raw
	}
	for k, c := range d.Credentials {
		c.Value = ""
		d.Credentials[k] = c
	}
	b, _ := json.Marshal(d)
	return b
}

// 値が空のクレデンシャルは同名の保存済みの値
func mergeCredentials(raw, old json.RawMessage) (json.RawMessage, error) {
	d, err := decodePolicy(raw)
	if err != nil {
		return nil, err
	}
	var prev policyDoc
	if old != nil {
		prev, _ = decodePolicy(old)
	}
	for k, c := range d.Credentials {
		if c.Value != "" {
			continue
		}
		p, ok := prev.Credentials[k]
		if !ok {
			return nil, fmt.Errorf("credential %q has no value: %w", k, apierr.ErrInvalid)
		}
		c.Value = p.Value
		d.Credentials[k] = c
	}
	return json.Marshal(d)
}

func validPolicyName(name string) error {
	if strings.TrimSpace(name) != name || name == "" || len(name) > 64 {
		return fmt.Errorf("name must be 1-64 characters without leading or trailing spaces: %w", apierr.ErrInvalid)
	}
	return nil
}

func (c *Cluster) policyView(p savedPolicy) EgressPolicy {
	created, updated := p.CreatedAt, p.UpdatedAt
	return EgressPolicy{ID: p.ID, Name: p.Name, Owner: p.Owner, Policy: redact(p.Policy), VMs: c.egress.attachedTo(p.ID), CreatedAt: &created, UpdatedAt: &updated}
}

// VMsはownerに一致するVMのみ
func (c *Cluster) presetView(id string, owner func(string) bool) EgressPolicy {
	c.mu.Lock()
	ids := []string{}
	for vmID, e := range c.vms {
		if owner(e.owner) {
			ids = append(ids, vmID)
		}
	}
	c.mu.Unlock()
	vms := []string{}
	for _, vmID := range ids {
		if c.egress.policyIDOf(vmID) == id {
			vms = append(vms, vmID)
		}
	}
	sort.Strings(vms)
	p := presets[id]
	return EgressPolicy{ID: id, Name: p.name, Preset: true, Policy: p.policy, VMs: vms}
}

// プリセット, 作成順の保存済みポリシ
func (c *Cluster) ListEgressPolicies(owner func(string) bool, withPresets bool) []EgressPolicy {
	out := []EgressPolicy{}
	if withPresets {
		for _, id := range presetOrder {
			out = append(out, c.presetView(id, owner))
		}
	}
	c.policies.mu.Lock()
	saved := make([]savedPolicy, 0, len(c.policies.data))
	for _, p := range c.policies.data {
		if owner(p.Owner) {
			saved = append(saved, p)
		}
	}
	c.policies.mu.Unlock()
	sort.Slice(saved, func(i, j int) bool { return saved[i].CreatedAt.Before(saved[j].CreatedAt) })
	for _, p := range saved {
		out = append(out, c.policyView(p))
	}
	return out
}

func (c *Cluster) GetEgressPolicy(owner, id string) (EgressPolicy, error) {
	if _, ok := presets[id]; ok {
		return c.presetView(id, func(o string) bool { return o == owner }), nil
	}
	c.policies.mu.Lock()
	p, ok := c.policies.data[id]
	c.policies.mu.Unlock()
	if !ok || p.Owner != owner {
		return EgressPolicy{}, apierr.ErrNotFound
	}
	return c.policyView(p), nil
}

func (c *Cluster) PolicyOwner(id string) (string, bool) {
	c.policies.mu.Lock()
	defer c.policies.mu.Unlock()
	p, ok := c.policies.data[id]
	return p.Owner, ok
}

// orchestratorのメッセージをそのまま応答
type invalidPolicyError struct{ msg string }

func (e invalidPolicyError) Error() string { return e.msg }
func (e invalidPolicyError) Unwrap() error { return apierr.ErrInvalid }

func (c *Cluster) validatePolicy(ctx context.Context, raw json.RawMessage) error {
	ids := c.connectedIDs()
	if len(ids) == 0 {
		return fmt.Errorf("no online node to validate the policy: %w", apierr.ErrUnavailable)
	}
	var last error
	for _, id := range ids {
		err := c.call(ctx, id, http.MethodPost, "/v1/egress/validate", raw, nil)
		var se *StatusError
		if errors.As(err, &se) && se.Code == http.StatusBadRequest {
			return invalidPolicyError{se.Message}
		}
		if err == nil {
			return nil
		}
		last = err
	}
	return last
}

func (c *Cluster) CreateEgressPolicy(ctx context.Context, owner, name string, raw json.RawMessage) (EgressPolicy, error) {
	if err := validPolicyName(name); err != nil {
		return EgressPolicy{}, err
	}
	merged, err := mergeCredentials(raw, nil)
	if err != nil {
		return EgressPolicy{}, err
	}
	if err := c.validatePolicy(ctx, merged); err != nil {
		return EgressPolicy{}, err
	}
	now := time.Now().UTC()
	c.policies.mu.Lock()
	defer c.policies.mu.Unlock()
	if c.policies.nameTaken(owner, name, "") {
		return EgressPolicy{}, fmt.Errorf("egress policy %q already exists: %w", name, apierr.ErrConflict)
	}
	var id string
	for {
		id = "egp-" + randomHex(4)
		if _, ok := c.policies.data[id]; !ok {
			break
		}
	}
	p := savedPolicy{ID: id, Name: name, Owner: owner, Policy: merged, CreatedAt: now, UpdatedAt: now}
	c.policies.data[id] = p
	if err := c.policies.save(); err != nil {
		delete(c.policies.data, id)
		return EgressPolicy{}, err
	}
	return EgressPolicy{ID: id, Name: name, Owner: owner, Policy: redact(merged), VMs: []string{}, CreatedAt: &now, UpdatedAt: &now}, nil
}

// 呼び出し側でmu取得済み
func (s *policyStore) nameTaken(owner, name, except string) bool {
	for id, p := range s.data {
		if id != except && p.Owner == owner && p.Name == name {
			return true
		}
	}
	return false
}

// attach中のVMへ反映, 未接続ノードは再接続時に再送
func (c *Cluster) UpdateEgressPolicy(ctx context.Context, owner, id, name string, raw json.RawMessage) (EgressPolicy, error) {
	if _, ok := presets[id]; ok {
		return EgressPolicy{}, fmt.Errorf("preset policies cannot be changed: %w", apierr.ErrConflict)
	}
	if err := validPolicyName(name); err != nil {
		return EgressPolicy{}, err
	}
	c.policies.mu.Lock()
	old, ok := c.policies.data[id]
	c.policies.mu.Unlock()
	if !ok || old.Owner != owner {
		return EgressPolicy{}, apierr.ErrNotFound
	}
	merged, err := mergeCredentials(raw, old.Policy)
	if err != nil {
		return EgressPolicy{}, err
	}
	if err := c.validatePolicy(ctx, merged); err != nil {
		return EgressPolicy{}, err
	}
	c.policies.mu.Lock()
	cur, ok := c.policies.data[id]
	if !ok || cur.Owner != owner {
		c.policies.mu.Unlock()
		return EgressPolicy{}, apierr.ErrNotFound
	}
	if c.policies.nameTaken(owner, name, id) {
		c.policies.mu.Unlock()
		return EgressPolicy{}, fmt.Errorf("egress policy %q already exists: %w", name, apierr.ErrConflict)
	}
	next := cur
	next.Name, next.Policy, next.UpdatedAt = name, merged, time.Now().UTC()
	c.policies.data[id] = next
	if err := c.policies.save(); err != nil {
		c.policies.data[id] = cur
		c.policies.mu.Unlock()
		return EgressPolicy{}, err
	}
	c.policies.mu.Unlock()
	c.applyToAttached(ctx, id, merged)
	return c.policyView(next), nil
}

// attach中のVMはDeny allへ切替
func (c *Cluster) DeleteEgressPolicy(ctx context.Context, owner, id string) error {
	if _, ok := presets[id]; ok {
		return fmt.Errorf("preset policies cannot be deleted: %w", apierr.ErrConflict)
	}
	c.policies.mu.Lock()
	p, ok := c.policies.data[id]
	if !ok || p.Owner != owner {
		c.policies.mu.Unlock()
		return apierr.ErrNotFound
	}
	delete(c.policies.data, id)
	if err := c.policies.save(); err != nil {
		c.policies.data[id] = p
		c.policies.mu.Unlock()
		return err
	}
	c.policies.mu.Unlock()
	c.applyToAttached(ctx, id, nil)
	return nil
}

func (c *Cluster) applyToAttached(ctx context.Context, policyID string, raw json.RawMessage) {
	for _, vmID := range c.egress.attachedTo(policyID) {
		e, ok := c.egress.get(vmID)
		if !ok {
			continue
		}
		var err error
		if raw == nil {
			err = c.egress.set(vmID, e.Node, "", nil)
		} else {
			err = c.egress.set(vmID, e.Node, policyID, raw)
		}
		if err != nil {
			c.log.Error("save egress policy", "vm", vmID, "err", err)
			continue
		}
		body := raw
		if body == nil {
			body = json.RawMessage("null")
		}
		if err := c.call(ctx, e.Node, http.MethodPut, "/v1/vms/"+url.PathEscape(vmID)+"/egress", body, nil); err != nil {
			c.log.Warn("apply egress policy", "node", e.Node, "vm", vmID, "err", err)
		}
	}
}

func (c *Cluster) resolvePolicy(owner, id string) (json.RawMessage, error) {
	if p, ok := presets[id]; ok {
		return p.policy, nil
	}
	c.policies.mu.Lock()
	defer c.policies.mu.Unlock()
	p, ok := c.policies.data[id]
	if !ok || p.Owner != owner {
		return nil, fmt.Errorf("egress policy %s not found: %w", id, apierr.ErrInvalid)
	}
	return p.Policy, nil
}

func (c *Cluster) resolveCreate(req *CreateRequest) error {
	if req.EgressPolicy == "" {
		return nil
	}
	if !isNull(req.Egress) {
		return fmt.Errorf("egress and egress_policy cannot be used together: %w", apierr.ErrInvalid)
	}
	raw, err := c.resolvePolicy(req.Owner, req.EgressPolicy)
	if err != nil {
		return err
	}
	req.Egress = raw
	return nil
}

func (c *Cluster) AttachEgressPolicy(ctx context.Context, vmID, owner, policyID string) error {
	raw, err := c.resolvePolicy(owner, policyID)
	if err != nil {
		return err
	}
	return c.updateEgress(ctx, vmID, policyID, raw)
}

func (c *Cluster) hasPolicyOwner(owner string) bool {
	c.policies.mu.Lock()
	defer c.policies.mu.Unlock()
	for _, p := range c.policies.data {
		if p.Owner == owner {
			return true
		}
	}
	return false
}

func (c *Cluster) deletePolicyOwner(owner string) error {
	c.policies.mu.Lock()
	defer c.policies.mu.Unlock()
	old := maps.Clone(c.policies.data)
	maps.DeleteFunc(c.policies.data, func(_ string, p savedPolicy) bool { return p.Owner == owner })
	if len(c.policies.data) == len(old) {
		return nil
	}
	if err := c.policies.save(); err != nil {
		c.policies.data = old
		return err
	}
	return nil
}

func (c *Cluster) renamePolicyOwner(from, to string) error {
	c.policies.mu.Lock()
	defer c.policies.mu.Unlock()
	changed := false
	for id, p := range c.policies.data {
		if p.Owner == from {
			p.Owner = to
			c.policies.data[id] = p
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return c.policies.save()
}
