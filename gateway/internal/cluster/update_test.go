package cluster

import (
	"context"
	"net/http"
	"slices"
	"testing"
)

func (f *fakeNode) updateRequests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.updates)
}

type updateNode struct {
	fake  *fakeNode
	cred  nodeCred
	close func()
}

func startUpdateNodes(t *testing.T, g *testGateway, fakes ...*fakeNode) []*updateNode {
	t.Helper()
	var out []*updateNode
	for i, f := range fakes {
		name := string(rune('a' + i))
		cred := g.join(t, name)
		n := &updateNode{fake: f, cred: cred, close: g.connect(t, cred, f.handler())}
		t.Cleanup(func() { n.close() })
		waitFor(t, "node "+name+" online", func() bool { return g.status(name) == StatusOnline })
		out = append(out, n)
	}
	return out
}

// orchestratorの再実行の模擬
func (g *testGateway) restart(t *testing.T, n *updateNode, version string) {
	t.Helper()
	n.close()
	n.fake.mu.Lock()
	n.fake.version = version
	n.fake.mu.Unlock()
	n.close = g.connect(t, n.cred, n.fake.handler())
}

func TestUpdateOneNodeAtATime(t *testing.T) {
	g := newTestGateway(t)
	g.c.version = "1.1.0"
	ctx := context.Background()
	nodes := startUpdateNodes(t, g,
		&fakeNode{vms: map[string]VM{}, version: "1.0.0", selfUpdate: true},
		&fakeNode{vms: map[string]VM{}, version: "1.0.0", selfUpdate: true},
		&fakeNode{vms: map[string]VM{}, version: "1.0.0"},
		&fakeNode{vms: map[string]VM{}, version: "1.1.0", selfUpdate: true},
	)
	total := func() (n int) {
		for _, u := range nodes {
			n += len(u.fake.updateRequests())
		}
		return n
	}
	g.c.checkNodes(ctx, false)
	waitFor(t, "first update request", func() bool { return total() == 1 })
	g.c.checkNodes(ctx, false)
	if total() != 1 {
		t.Fatalf("update requests after second round: %d", total())
	}
	first, second := nodes[0], nodes[1]
	if len(first.fake.updateRequests()) == 0 {
		first, second = second, first
	}
	if got := first.fake.updateRequests(); got[0] != "1.1.0" {
		t.Errorf("requested version %v", got)
	}
	g.restart(t, first, "1.1.0")
	waitFor(t, "updated node reconnect", func() bool {
		g.c.upd.mu.Lock()
		defer g.c.upd.mu.Unlock()
		return g.c.upd.node == ""
	})
	g.c.checkNodes(ctx, false)
	waitFor(t, "second node update request", func() bool { return len(second.fake.updateRequests()) == 1 })
	if total() != 2 {
		t.Errorf("total requests %d", total())
	}
	if f := g.c.UpdateFailures(); f != 0 {
		t.Errorf("failures %d", f)
	}
}

func TestUpdateFailureNotRetried(t *testing.T) {
	g := newTestGateway(t)
	g.c.version = "1.1.0"
	ctx := context.Background()
	nodes := startUpdateNodes(t, g,
		&fakeNode{vms: map[string]VM{}, version: "1.0.0", selfUpdate: true, updateStatus: http.StatusBadGateway},
	)
	g.c.checkNodes(ctx, false)
	waitFor(t, "failure recorded", func() bool { return g.c.UpdateFailures() == 1 })
	g.c.checkNodes(ctx, false)
	if n := len(nodes[0].fake.updateRequests()); n != 1 {
		t.Errorf("requests %d", n)
	}
}

func TestUpdateReconnectWithOldVersionFails(t *testing.T) {
	g := newTestGateway(t)
	g.c.version = "1.1.0"
	ctx := context.Background()
	nodes := startUpdateNodes(t, g, &fakeNode{vms: map[string]VM{}, version: "1.0.0", selfUpdate: true})
	g.c.checkNodes(ctx, false)
	waitFor(t, "update request", func() bool { return len(nodes[0].fake.updateRequests()) == 1 })
	g.restart(t, nodes[0], "1.0.0")
	waitFor(t, "failure recorded", func() bool { return g.c.UpdateFailures() == 1 })
	g.c.checkNodes(ctx, false)
	if n := len(nodes[0].fake.updateRequests()); n != 1 {
		t.Errorf("requests %d", n)
	}
}

func TestNoUpdateFromDevGateway(t *testing.T) {
	g := newTestGateway(t)
	g.c.version = "dev"
	nodes := startUpdateNodes(t, g, &fakeNode{vms: map[string]VM{}, version: "1.0.0", selfUpdate: true})
	g.c.checkNodes(context.Background(), false)
	if n := len(nodes[0].fake.updateRequests()); n != 0 {
		t.Errorf("requests %d", n)
	}
}

func TestIncompatibleNodeUpdatedBeforeRejection(t *testing.T) {
	g := newTestGateway(t)
	g.c.version = "1.1.0"
	f := &fakeNode{vms: map[string]VM{}, version: "1.0.0", selfUpdate: true, noAPIVersion: true}
	cred := g.join(t, "a")
	defer g.connect(t, cred, f.handler())()
	waitFor(t, "update request", func() bool { return len(f.updateRequests()) == 1 })
	if s := g.status("a"); s == StatusOnline {
		t.Errorf("incompatible node registered")
	}
}
