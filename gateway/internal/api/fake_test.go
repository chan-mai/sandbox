package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chan-mai/sandbox/gateway/internal/apierr"
	"github.com/chan-mai/sandbox/gateway/internal/cluster"
)

type fakeBackend struct {
	vms           map[string]cluster.VM
	created       []cluster.CreateRequest
	renamed       [][2]string
	deletedOwners []string
	nodes         []cluster.NodeView
	egress        map[string]string
	// VM IDからowner/policy ID
	attached map[string]string
	policies []cluster.EgressPolicy
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{vms: map[string]cluster.VM{}}
}

func (f *fakeBackend) ListVMs(context.Context) []cluster.VM {
	out := []cluster.VM{}
	for _, v := range f.vms {
		out = append(out, v)
	}
	return out
}

func (f *fakeBackend) GetVM(_ context.Context, id string, _ bool) (cluster.VM, error) {
	v, ok := f.vms[id]
	if !ok {
		return cluster.VM{}, apierr.ErrNotFound
	}
	return v, nil
}

func (f *fakeBackend) CreateVM(_ context.Context, req cluster.CreateRequest, _ url.Values) (cluster.VM, error) {
	f.created = append(f.created, req)
	v := cluster.VM{ID: "vm-000000ff", Owner: req.Owner, Name: req.Name, Node: "n1", State: "running"}
	f.vms[v.ID] = v
	return v, nil
}

func (f *fakeBackend) Restore(context.Context, string, cluster.CreateRequest, url.Values) (cluster.VM, error) {
	return cluster.VM{}, errors.New("not implemented")
}

func (f *fakeBackend) VMAction(_ context.Context, id, action string, _ url.Values) (cluster.VM, error) {
	v := f.vms[id]
	v.State = action
	return v, nil
}

func (f *fakeBackend) RenameVM(_ context.Context, id, name string) (cluster.VM, error) {
	v := f.vms[id]
	v.Name = name
	f.vms[id] = v
	return v, nil
}

func (f *fakeBackend) UpdateEnv(_ context.Context, id string, env map[string]*string, replace bool) (cluster.VM, error) {
	v := f.vms[id]
	keys := map[string]bool{}
	if !replace {
		for _, k := range v.EnvKeys {
			keys[k] = true
		}
	}
	for k, val := range env {
		keys[k] = val != nil
	}
	v.EnvKeys = nil
	for k, ok := range keys {
		if ok {
			v.EnvKeys = append(v.EnvKeys, k)
		}
	}
	slices.Sort(v.EnvKeys)
	f.vms[id] = v
	return v, nil
}

func (f *fakeBackend) UpdateEgress(_ context.Context, id string, policy json.RawMessage) error {
	if f.egress == nil {
		f.egress = map[string]string{}
	}
	f.egress[id] = string(policy)
	return nil
}

func (f *fakeBackend) AttachEgressPolicy(_ context.Context, vmID, owner, policyID string) error {
	if f.attached == nil {
		f.attached = map[string]string{}
	}
	f.attached[vmID] = owner + "/" + policyID
	return nil
}

func (f *fakeBackend) ListEgressPolicies(owner func(string) bool, _ bool) []cluster.EgressPolicy {
	out := []cluster.EgressPolicy{}
	for _, p := range f.policies {
		if owner(p.Owner) {
			out = append(out, p)
		}
	}
	return out
}

func (f *fakeBackend) GetEgressPolicy(owner, id string) (cluster.EgressPolicy, error) {
	for _, p := range f.policies {
		if p.ID == id && p.Owner == owner {
			return p, nil
		}
	}
	return cluster.EgressPolicy{}, apierr.ErrNotFound
}

func (f *fakeBackend) CreateEgressPolicy(_ context.Context, owner, name string, policy json.RawMessage) (cluster.EgressPolicy, error) {
	p := cluster.EgressPolicy{ID: "egp-" + owner, Name: name, Owner: owner, Policy: policy}
	f.policies = append(f.policies, p)
	return p, nil
}

func (f *fakeBackend) UpdateEgressPolicy(_ context.Context, owner, id, name string, policy json.RawMessage) (cluster.EgressPolicy, error) {
	for i, p := range f.policies {
		if p.ID == id && p.Owner == owner {
			f.policies[i].Name, f.policies[i].Policy = name, policy
			return f.policies[i], nil
		}
	}
	return cluster.EgressPolicy{}, apierr.ErrNotFound
}

func (f *fakeBackend) DeleteEgressPolicy(_ context.Context, owner, id string) error {
	for i, p := range f.policies {
		if p.ID == id && p.Owner == owner {
			f.policies = append(f.policies[:i], f.policies[i+1:]...)
			return nil
		}
	}
	return apierr.ErrNotFound
}

func (f *fakeBackend) EgressLogs(context.Context, string, int) ([]json.RawMessage, error) {
	return []json.RawMessage{json.RawMessage(`{"decision":"deny"}`)}, nil
}

func (f *fakeBackend) DeleteVM(_ context.Context, id string) error {
	delete(f.vms, id)
	return nil
}

func (f *fakeBackend) CreateSnapshot(context.Context, string) (cluster.Snapshot, error) {
	return cluster.Snapshot{}, errors.New("not implemented")
}
func (f *fakeBackend) ListSnapshots(context.Context) []cluster.Snapshot { return nil }
func (f *fakeBackend) GetSnapshot(context.Context, string) (cluster.Snapshot, error) {
	return cluster.Snapshot{}, apierr.ErrNotFound
}
func (f *fakeBackend) DeleteSnapshot(context.Context, string) error { return nil }
func (f *fakeBackend) Images(context.Context) []map[string]any      { return nil }
func (f *fakeBackend) DialVM(context.Context, string, string, int) (net.Conn, error) {
	return nil, &cluster.StatusError{Code: http.StatusServiceUnavailable, Message: "vm is starting, retry later", RetryAfter: "5"}
}

func (f *fakeBackend) HasOwner(owner string) bool {
	for _, v := range f.vms {
		if v.Owner == owner {
			return true
		}
	}
	return false
}

func (f *fakeBackend) RenameOwner(_ context.Context, from, to string) error {
	f.renamed = append(f.renamed, [2]string{from, to})
	return nil
}

func (f *fakeBackend) DeleteOwner(_ context.Context, owner string) error {
	f.deletedOwners = append(f.deletedOwners, owner)
	for id, v := range f.vms {
		if v.Owner == owner {
			delete(f.vms, id)
		}
	}
	return nil
}

func (f *fakeBackend) Nodes() []cluster.NodeView { return f.nodes }
func (f *fakeBackend) AddNode(name string) (cluster.AddedNode, error) {
	if err := cluster.ValidateNodeName(name); err != nil {
		return cluster.AddedNode{}, err
	}
	n := cluster.NodeView{ID: "node-00000001", Name: name, Status: cluster.StatusPending}
	f.nodes = append(f.nodes, n)
	return cluster.AddedNode{NodeView: n, Join: cluster.JoinToken{Token: "sbj_x.y", Command: "sudo orchestrator join gw:7443 sbj_x.y"}}, nil
}
func (f *fakeBackend) JoinToken(string) (cluster.JoinToken, error) { return cluster.JoinToken{}, nil }
func (f *fakeBackend) DeleteNode(string) error                     { return nil }

func TestVMOwnership(t *testing.T) {
	s, st := newAccountServer(t)
	fb := s.b.(*fakeBackend)
	fb.vms["vm-00000001"] = cluster.VM{ID: "vm-00000001", Owner: "alice", Node: "n1"}
	fb.vms["vm-00000002"] = cluster.VM{ID: "vm-00000002", Owner: "bob", Node: "n2"}
	alice, _, _ := st.CreateSession("alice")
	_, bobKey, _ := st.CreateAPIKey("bob", "ci", 0)
	h := s.Handler()
	call := func(method, path, token, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if code, body := call("GET", "/v1/vms", bobKey, ""); code != 200 || strings.Contains(body, "vm-00000001") || !strings.Contains(body, `"node": "n2"`) {
		t.Errorf("bob list: %d %s", code, body)
	}
	if code, _ := call("GET", "/v1/vms/vm-00000001", bobKey, ""); code != 404 {
		t.Errorf("bob get alice vm: %d", code)
	}
	if code, _ := call("POST", "/v1/vms/vm-00000001/stop", bobKey, ""); code != 404 {
		t.Errorf("bob stop alice vm: %d", code)
	}
	if code, _ := call("GET", "/v1/admin/vms", bobKey, ""); code != 403 {
		t.Errorf("bob admin list: %d", code)
	}
	if code, body := call("GET", "/v1/admin/vms?node=n2", alice, ""); code != 200 || !strings.Contains(body, "vm-00000002") || strings.Contains(body, "vm-00000001") {
		t.Errorf("admin list by node: %d %s", code, body)
	}
	if code, _ := call("PATCH", "/v1/vms/vm-00000001", bobKey, `{"name":"x"}`); code != 404 || fb.vms["vm-00000001"].Name != "" {
		t.Errorf("bob rename alice vm: %d", code)
	}
	if code, body := call("PATCH", "/v1/vms/vm-00000002", bobKey, `{"name":"web"}`); code != 200 || !strings.Contains(body, `"name": "web"`) {
		t.Errorf("rename: %d %s", code, body)
	}
	if code, _ := call("PATCH", "/v1/vms/vm-00000002", bobKey, `{"name":" web"}`); code != 400 {
		t.Errorf("rename with invalid name: %d", code)
	}
	if code, _ := call("PATCH", "/v1/vms/vm-00000002", bobKey, `{}`); code != 400 {
		t.Errorf("rename without name: %d", code)
	}
	if code, _ := call("PATCH", "/v1/vms/vm-00000002", bobKey, `{"name":""}`); code != 200 || fb.vms["vm-00000002"].Name != "" {
		t.Errorf("clear name: %d", code)
	}
	if code, _ := call("PATCH", "/v1/admin/vms/vm-00000002", alice, `{"name":"by-admin"}`); code != 200 || fb.vms["vm-00000002"].Name != "by-admin" {
		t.Errorf("admin rename: %d", code)
	}
	if code, _ := call("POST", "/v1/vms", bobKey, `{"name":"x","vcpus":2}`); code != 201 || fb.created[0].Owner != "bob" || *fb.created[0].VCPUs != 2 {
		t.Errorf("create: %d %+v", code, fb.created)
	}
	if code, _ := call("POST", "/v1/vms", bobKey, `{"owner":"alice"}`); code != 400 {
		t.Errorf("create with owner field: %d", code)
	}
	if code, _ := call("POST", "/v1/vms", bobKey, `{"egress":{"rules":[{"host":"*"}]}}`); code != 201 || string(fb.created[len(fb.created)-1].Egress) != `{"rules":[{"host":"*"}]}` {
		t.Errorf("create with egress: %d %+v", code, fb.created)
	}
	if code, _ := call("PUT", "/v1/vms/vm-00000001/egress", bobKey, `{"rules":[]}`); code != 404 || fb.egress["vm-00000001"] != "" {
		t.Errorf("bob update alice egress: %d", code)
	}
	if code, _ := call("PUT", "/v1/vms/vm-00000002/egress", bobKey, `{"rules":`); code != 400 {
		t.Errorf("invalid egress body: %d", code)
	}
	if code, _ := call("PUT", "/v1/vms/vm-00000002/egress", bobKey, `{"rules":[]}`); code != 204 || fb.egress["vm-00000002"] != `{"rules":[]}` {
		t.Errorf("update egress: %d %v", code, fb.egress)
	}
	if code, _ := call("PUT", "/v1/admin/vms/vm-00000001/egress", alice, `null`); code != 204 || fb.egress["vm-00000001"] != "null" {
		t.Errorf("admin update egress: %d %v", code, fb.egress)
	}
	if code, body := call("GET", "/v1/vms/vm-00000002/egress/logs?limit=10", bobKey, ""); code != 200 || !strings.Contains(body, "deny") {
		t.Errorf("egress logs: %d %s", code, body)
	}
	if code, _ := call("GET", "/v1/vms/vm-00000001/egress/logs", bobKey, ""); code != 404 {
		t.Errorf("bob alice egress logs: %d", code)
	}
	if code, _ := call("POST", "/v1/vms", bobKey, `{"egress_policy":"allow-web"}`); code != 201 || fb.created[len(fb.created)-1].EgressPolicy != "allow-web" {
		t.Errorf("create with egress_policy: %d %+v", code, fb.created)
	}
	if code, _ := call("POST", "/v1/egress-policies", bobKey, `{"name":"npm","policy":{"rules":[{"host":"registry.npmjs.org"}]}}`); code != 201 {
		t.Errorf("create egress policy: %d", code)
	}
	if code, body := call("GET", "/v1/egress-policies", bobKey, ""); code != 200 || !strings.Contains(body, "egp-bob") {
		t.Errorf("list egress policies: %d %s", code, body)
	}
	if code, _ := call("GET", "/v1/egress-policies/egp-bob", alice, ""); code != 404 {
		t.Errorf("alice get bob egress policy: %d", code)
	}
	if code, body := call("PUT", "/v1/egress-policies/egp-bob", bobKey, `{"name":"npm2","policy":{"rules":[]}}`); code != 200 || !strings.Contains(body, "npm2") {
		t.Errorf("update egress policy: %d %s", code, body)
	}
	if code, body := call("GET", "/v1/admin/egress-policies?owner=bob", alice, ""); code != 200 || !strings.Contains(body, "egp-bob") {
		t.Errorf("admin list egress policies: %d %s", code, body)
	}
	if code, _ := call("GET", "/v1/admin/egress-policies", bobKey, ""); code != 403 {
		t.Errorf("bob admin list egress policies: %d", code)
	}
	if code, _ := call("PUT", "/v1/vms/vm-00000001/egress-policy", bobKey, `{"policy_id":"egp-bob"}`); code != 404 || fb.attached["vm-00000001"] != "" {
		t.Errorf("bob attach to alice vm: %d", code)
	}
	if code, _ := call("PUT", "/v1/vms/vm-00000002/egress-policy", bobKey, `{}`); code != 400 {
		t.Errorf("attach without policy_id: %d", code)
	}
	if code, _ := call("PUT", "/v1/vms/vm-00000002/egress-policy", bobKey, `{"policy_id":"egp-bob"}`); code != 204 || fb.attached["vm-00000002"] != "bob/egp-bob" {
		t.Errorf("attach: %d %v", code, fb.attached)
	}
	// adminはVM所有者のポリシ
	if code, _ := call("PUT", "/v1/admin/vms/vm-00000002/egress-policy", alice, `{"policy_id":"deny-all"}`); code != 204 || fb.attached["vm-00000002"] != "bob/deny-all" {
		t.Errorf("admin attach: %d %v", code, fb.attached)
	}
	if code, _ := call("DELETE", "/v1/egress-policies/egp-bob", alice, ""); code != 404 {
		t.Errorf("alice delete bob egress policy: %d", code)
	}
	if code, _ := call("DELETE", "/v1/egress-policies/egp-bob", bobKey, ""); code != 204 || len(fb.policies) != 0 {
		t.Errorf("delete egress policy: %d", code)
	}
	if code, _ := call("POST", "/v1/admin/nodes", bobKey, `{"name":"n3"}`); code != 403 {
		t.Errorf("non-admin add node: %d", code)
	}
	_, aliceKey, _ := st.CreateAPIKey("alice", "ci", 0)
	if code, _ := call("POST", "/v1/admin/nodes", aliceKey, `{"name":"n3"}`); code != 403 {
		t.Errorf("admin api key add node: %d", code)
	}
	if code, body := call("POST", "/v1/admin/nodes", alice, `{"name":"n3"}`); code != 201 || !strings.Contains(body, "orchestrator join") {
		t.Errorf("admin add node: %d %s", code, body)
	}
	if code, _ := call("POST", "/v1/admin/nodes", alice, `{"name":"Bad Name"}`); code != 400 {
		t.Errorf("invalid node name: %d", code)
	}
	if code, body := call("GET", "/v1/admin/nodes", alice, ""); code != 200 || !strings.Contains(body, `"n3"`) {
		t.Errorf("list nodes: %d %s", code, body)
	}
}

func TestProxyRelaysNodeStatus(t *testing.T) {
	s, _ := newAccountServer(t)
	token, _ := s.auth.IssueAccess("vm-00000001", ScopeAgent, time.Minute, time.Now())
	r := httptest.NewRequest("GET", "/vms/vm-00000001/agent/health", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "5" {
		t.Errorf("proxy status: %d retry-after=%q %s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
}

func TestRenameFollowsAllNodes(t *testing.T) {
	s, st := newAccountServer(t)
	fb := s.b.(*fakeBackend)
	session, _, _ := st.CreateSession("bob")
	r := httptest.NewRequest("PATCH", "/v1/me", strings.NewReader(`{"name":"bobby"}`))
	r.Header.Set("Authorization", "Bearer "+session)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 200 || len(fb.renamed) != 1 || fb.renamed[0] != [2]string{"bob", "bobby"} {
		t.Errorf("rename: %d %v", w.Code, fb.renamed)
	}
}

func TestUpdateEnv(t *testing.T) {
	s, st := newAccountServer(t)
	fb := s.b.(*fakeBackend)
	fb.vms["vm-00000001"] = cluster.VM{ID: "vm-00000001", Owner: "alice", Node: "n1"}
	_, bobKey, _ := st.CreateAPIKey("bob", "ci", 0)
	_, aliceKey, _ := st.CreateAPIKey("alice", "ci", 0)
	h := s.Handler()
	call := func(method, path, token, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if code, _ := call("PUT", "/v1/vms/vm-00000001/env", bobKey, `{"env":{"A":"1"}}`); code != 404 {
		t.Errorf("bob set alice env: %d", code)
	}
	if code, _ := call("PUT", "/v1/vms/vm-00000001/env", aliceKey, `{}`); code != 400 {
		t.Errorf("missing env: %d", code)
	}
	if code, body := call("PUT", "/v1/vms/vm-00000001/env", aliceKey, `{"env":{"B":"secret","A":"1"}}`); code != 200 || !strings.Contains(body, `"env_keys": [`) || strings.Contains(body, "secret") {
		t.Errorf("put env: %d %s", code, body)
	}
	if code, _ := call("PATCH", "/v1/vms/vm-00000001/env", aliceKey, `{"env":{"A":null,"C":"x"}}`); code != 200 || !slices.Equal(fb.vms["vm-00000001"].EnvKeys, []string{"B", "C"}) {
		t.Errorf("patch env: %d %v", code, fb.vms["vm-00000001"].EnvKeys)
	}
	if code, _ := call("POST", "/v1/vms", aliceKey, `{"env":{"K":"v"}}`); code != 201 || fb.created[len(fb.created)-1].Env["K"] != "v" {
		t.Errorf("create with env: %d %+v", code, fb.created)
	}
}
