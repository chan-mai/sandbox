package cluster

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chan-mai/sandbox/gateway/internal/apierr"
	"github.com/chan-mai/sandbox/gateway/internal/pki"
)

// orchestratorの内部APIの模擬
type fakeNode struct {
	mu       sync.Mutex
	vms      map[string]VM
	free     int
	echoAddr string
	renamed  []string
	egress   map[string]string
	created  []CreateRequest
	caKey    *ecdsa.PrivateKey
	caCert   string
	caRoot   string
	// 互換バージョン未対応のorchestratorの模擬
	noAPIVersion bool
	// 空は"test"
	version    string
	selfUpdate bool
	// 0は202
	updateStatus int
	updates      []string
}

func (f *fakeNode) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/node", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		info := NodeInfo{Version: cmp.Or(f.version, "test"), APIVersion: minNodeAPIVersion, SelfUpdate: f.selfUpdate, Capacity: Capacity{MemoryFreeMiB: f.free, Shapes: []Shape{{2, 2048}, {4, 4096}}}}
		if f.noAPIVersion {
			info.APIVersion = 0
		}
		json.NewEncoder(w).Encode(info)
	})
	mux.HandleFunc("POST /v1/update", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Version string }
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.updates = append(f.updates, req.Version)
		w.WriteHeader(cmp.Or(f.updateStatus, http.StatusAccepted))
	})
	mux.HandleFunc("GET /v1/vms", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		out := []VM{}
		for _, v := range f.vms {
			out = append(out, v)
		}
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("GET /v1/snapshots", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("[]")) })
	mux.HandleFunc("PUT /v1/vms/{id}/egress", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if _, ok := f.vms[r.PathValue("id")]; !ok {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"error":"not found"}`))
			return
		}
		if strings.Contains(string(b), "invalid") {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"invalid egress policy"}`))
			return
		}
		if f.egress == nil {
			f.egress = map[string]string{}
		}
		f.egress[r.PathValue("id")] = string(b)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/egress/validate", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "invalid") {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"invalid egress policy: bad rule"}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /v1/egress/csr", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.caKey == nil {
			f.caKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		}
		der, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, f.caKey)
		json.NewEncoder(w).Encode(map[string]string{"csr": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))})
	})
	mux.HandleFunc("PUT /v1/egress/ca", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.caCert, f.caRoot = req["cert"], req["root"]
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/vms", func(w http.ResponseWriter, r *http.Request) {
		var req CreateRequest
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.created = append(f.created, req)
		if f.free < 2048 {
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte(`{"error":"insufficient host capacity"}`))
			return
		}
		f.free -= 2048
		v := VM{ID: req.ID, Owner: req.Owner, Name: req.Name, State: "running", CreatedAt: time.Now(), Image: json.RawMessage(`{}`)}
		f.vms[v.ID] = v
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(v)
	})
	mux.HandleFunc("GET /v1/vms/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		v, ok := f.vms[r.PathValue("id")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"error":"not found"}`))
			return
		}
		json.NewEncoder(w).Encode(v)
	})
	mux.HandleFunc("PATCH /v1/vms/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		defer f.mu.Unlock()
		v, ok := f.vms[r.PathValue("id")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"error":"not found"}`))
			return
		}
		v.Name = req["name"]
		f.vms[v.ID] = v
		json.NewEncoder(w).Encode(v)
	})
	mux.HandleFunc("DELETE /v1/vms/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		delete(f.vms, r.PathValue("id"))
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/owners/delete", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		maps.DeleteFunc(f.vms, func(_ string, v VM) bool { return v.Owner == req["owner"] })
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/owners/rename", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.renamed = append(f.renamed, req["from"]+">"+req["to"])
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			mux.ServeHTTP(w, r)
			return
		}
		up, err := net.Dial("tcp", f.echoAddr)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer up.Close()
		w.WriteHeader(http.StatusOK)
		rc := http.NewResponseController(w)
		rc.Flush()
		fmt.Fprintf(up, "%s %s\n", r.Host, r.Header.Get(DialHeader))
		go io.Copy(up, r.Body)
		buf := make([]byte, 4096)
		for {
			n, err := up.Read(buf)
			if n > 0 {
				w.Write(buf[:n])
				rc.Flush()
			}
			if err != nil {
				return
			}
		}
	})
}

func echoServer(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().String()
}

type testGateway struct {
	c    *Cluster
	addr string
}

func newTestGateway(t *testing.T) *testGateway {
	t.Helper()
	dir := t.TempDir()
	ca, err := pki.LoadCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	egressCA, err := pki.LoadEgressCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Open(Options{CA: ca, EgressCA: egressCA, StorePath: filepath.Join(dir, "nodes.json"), EgressPath: filepath.Join(dir, "egress.json"), PoliciesPath: filepath.Join(dir, "egress-policies.json"), Advertise: ln.Addr().String()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go c.ServeTunnels(ctx, ln)
	return &testGateway{c: c, addr: ln.Addr().String()}
}

type nodeCred struct {
	cert tls.Certificate
	ca   *x509.CertPool
}

func csr(t *testing.T) (*ecdsa.PrivateKey, string) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}

func postCert(cfg *tls.Config, addr, path string, body any) (certResponse, int, error) {
	b, _ := json.Marshal(body)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}}
	defer client.CloseIdleConnections()
	res, err := client.Post("https://"+addr+path, "application/json", bytes.NewReader(b))
	if err != nil {
		return certResponse{}, 0, err
	}
	defer res.Body.Close()
	var out certResponse
	json.NewDecoder(res.Body).Decode(&out)
	return out, res.StatusCode, nil
}

func keyPair(t *testing.T, certPEM string, key *ecdsa.PrivateKey) tls.Certificate {
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	cert, err := tls.X509KeyPair([]byte(certPEM), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func (g *testGateway) join(t *testing.T, name string) nodeCred {
	t.Helper()
	added, err := g.c.AddNode(name)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(added.Join.Command, "sudo orchestrator join "+g.addr+" sbj_") {
		t.Fatalf("join command %q", added.Join.Command)
	}
	key, req := csr(t)
	cfg := &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}}
	res, code, err := postCert(cfg, g.addr, "/join", map[string]string{"token": added.Join.Token, "csr": req})
	if err != nil || code != 200 {
		t.Fatalf("join: %d %v", code, err)
	}
	if _, code, _ := postCert(cfg, g.addr, "/join", map[string]string{"token": added.Join.Token, "csr": req}); code != http.StatusUnauthorized {
		t.Errorf("reused join token: %d", code)
	}
	caCert, _ := pki.ParseCertPEM([]byte(res.CA))
	if !strings.HasSuffix(added.Join.Token, "."+pki.SPKIHash(caCert)) {
		t.Error("join token lacks CA hash")
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return nodeCred{cert: keyPair(t, res.Cert, key), ca: pool}
}

func (n nodeCred) config(proto string) *tls.Config {
	return &tls.Config{ServerName: pki.ServerName, RootCAs: n.ca, Certificates: []tls.Certificate{n.cert}, NextProtos: []string{proto}}
}

func (g *testGateway) connect(t *testing.T, cred nodeCred, h http.Handler) func() {
	t.Helper()
	tc, err := tls.Dial("tcp", g.addr, cred.config("h2"))
	if err != nil {
		t.Fatal(err)
	}
	ln := &oneConnListener{conn: tc, done: make(chan struct{})}
	srv := &http.Server{Handler: h, ConnState: func(_ net.Conn, s http.ConnState) {
		if s == http.StateClosed {
			ln.Close()
		}
	}}
	go srv.Serve(ln)
	return func() { tc.Close() }
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for range 100 {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func (g *testGateway) status(name string) NodeStatus {
	v, _ := g.c.NodeByName(name)
	return v.Status
}

func TestMultiNode(t *testing.T) {
	g := newTestGateway(t)
	ctx := context.Background()
	echo := echoServer(t)
	n1 := &fakeNode{vms: map[string]VM{"vm-00000001": {ID: "vm-00000001", Owner: "alice"}}, free: 2048, echoAddr: echo}
	n2 := &fakeNode{vms: map[string]VM{}, free: 8192, echoAddr: echo}
	c1, c2 := g.join(t, "n1"), g.join(t, "n2")
	if g.status("n1") != StatusPending {
		t.Errorf("status before connect: %s", g.status("n1"))
	}
	close1 := g.connect(t, c1, n1.handler())
	g.connect(t, c2, n2.handler())
	waitFor(t, "nodes online", func() bool { return g.status("n1") == StatusOnline && g.status("n2") == StatusOnline })

	v, err := g.c.GetVM(ctx, "vm-00000001", true)
	if err != nil || v.Node != "n1" || v.Owner != "alice" {
		t.Fatalf("get existing vm: %+v %v", v, err)
	}
	// 空きの多いn2が優先
	a, err := g.c.CreateVM(ctx, CreateRequest{Owner: "bob"}, nil)
	if err != nil || a.Node != "n2" || !strings.HasPrefix(a.ID, "vm-") || a.ID == "vm-00000001" {
		t.Fatalf("create: %+v %v", a, err)
	}
	waitFor(t, "n2 capacity refreshed", func() bool { return g.freeMiB("n2") == 6144 })
	// 更新前の空き容量でn2が先頭, 503でn1へ
	n2.mu.Lock()
	n2.free = 0
	n2.mu.Unlock()
	if b, err := g.c.CreateVM(ctx, CreateRequest{Owner: "bob"}, nil); err != nil || b.Node != "n1" {
		t.Errorf("fallback to n1: %+v %v", b, err)
	}
	if _, err := g.c.CreateVM(ctx, CreateRequest{Owner: "bob"}, nil); err == nil {
		t.Error("create without capacity succeeded")
	}
	if len(n1.vms) != 2 || len(n2.vms) != 1 {
		t.Errorf("placement: n1=%d n2=%d", len(n1.vms), len(n2.vms))
	}
	four := 4
	if _, err := g.c.CreateVM(ctx, CreateRequest{VCPUs: &four, MemoryMiB: new(int)}, nil); !errors.Is(err, apierr.ErrNoCapacity) {
		t.Errorf("disallowed shape: %v", err)
	}
	if vms := g.c.ListVMs(ctx); len(vms) != 3 {
		t.Errorf("list: %d", len(vms))
	}
	if !g.c.HasOwner("alice") || g.c.HasOwner("carol") {
		t.Error("HasOwner")
	}

	conn, err := g.c.DialVM(ctx, a.ID, "vsock", 8080)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conn, "hello\n")
	buf := make([]byte, 64)
	got := ""
	for !strings.Contains(got, "hello") {
		n, err := conn.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		got += string(buf[:n])
	}
	conn.Close()
	if !strings.HasPrefix(got, a.ID+":8080 vsock\n") {
		t.Errorf("tunnel target: %q", got)
	}

	if v, err := g.c.RenameVM(ctx, a.ID, "renamed"); err != nil || v.Name != "renamed" || v.Node != a.Node {
		t.Errorf("rename vm: %+v %v", v, err)
	}
	if _, err := g.c.RenameVM(ctx, "vm-0000ffff", "x"); !errors.Is(err, apierr.ErrNotFound) {
		t.Errorf("rename unknown vm: %v", err)
	}
	if err := g.c.RenameOwner(ctx, "bob", "bobby"); err != nil {
		t.Fatal(err)
	}
	if len(n1.renamed) != 1 || len(n2.renamed) != 1 || !g.c.HasOwner("bobby") {
		t.Errorf("rename: %v %v", n1.renamed, n2.renamed)
	}

	close1()
	waitFor(t, "n1 offline", func() bool { return g.status("n1") == StatusOffline })
	if _, err := g.c.GetVM(ctx, "vm-00000001", true); !errors.Is(err, apierr.ErrUnavailable) {
		t.Errorf("get on offline node: %v", err)
	}
	if err := g.c.RenameOwner(ctx, "bobby", "bob"); !errors.Is(err, apierr.ErrUnavailable) {
		t.Errorf("rename with offline node: %v", err)
	}
	if vms := g.c.ListVMs(ctx); len(vms) != 1 {
		t.Errorf("list with offline node: %d", len(vms))
	}
	if !g.c.HasOwner("alice") {
		t.Error("owner on offline node forgotten")
	}
	g.connect(t, c1, n1.handler())
	waitFor(t, "n1 reconnected", func() bool { return g.status("n1") == StatusOnline })

	if err := g.c.egress.set(a.ID, idOf(g, "n2"), "", json.RawMessage(`{"rules":[{"host":"*"}]}`)); err != nil {
		t.Fatal(err)
	}
	if err := g.c.DeleteNode(idOf(g, "n2")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.c.GetVM(ctx, a.ID, false); !errors.Is(err, apierr.ErrNotFound) {
		t.Errorf("vm of deleted node: %v", err)
	}
	if _, ok := g.c.egress.get(a.ID); ok {
		t.Error("egress of deleted node kept")
	}
	if _, err := g.c.NodeByName("n2"); err == nil {
		t.Error("deleted node listed")
	}
	g.connect(t, c2, n2.handler())
	time.Sleep(100 * time.Millisecond)
	if _, err := g.c.NodeByName("n2"); err == nil {
		t.Error("deleted node reconnected")
	}
}

func (g *testGateway) freeMiB(name string) int {
	id := idOf(g, name)
	g.c.mu.Lock()
	defer g.c.mu.Unlock()
	if n := g.c.nodes[id]; n != nil && n.info != nil {
		return n.info.Capacity.MemoryFreeMiB
	}
	return -1
}

func idOf(g *testGateway, name string) string {
	v, _ := g.c.NodeByName(name)
	return v.ID
}

func TestRenewAndRotateTunnel(t *testing.T) {
	g := newTestGateway(t)
	ctx := context.Background()
	n := &fakeNode{vms: map[string]VM{"vm-00000001": {ID: "vm-00000001"}}, free: 4096, echoAddr: echoServer(t)}
	cred := g.join(t, "n1")
	g.connect(t, cred, n.handler())
	waitFor(t, "online", func() bool { return g.status("n1") == StatusOnline })
	id := idOf(g, "n1")
	tunnels := func() int {
		g.c.mu.Lock()
		defer g.c.mu.Unlock()
		return len(g.c.nodes[id].tunnels)
	}

	stream, err := g.c.DialVM(ctx, "vm-00000001", "tcp", 3000)
	if err != nil {
		t.Fatal(err)
	}

	key, req := csr(t)
	if _, code, _ := postCert(&tls.Config{ServerName: pki.ServerName, RootCAs: cred.ca, NextProtos: []string{"http/1.1"}}, g.addr, "/renew", map[string]string{"csr": req}); code != http.StatusUnauthorized {
		t.Errorf("renew without client cert: %d", code)
	}
	res, code, err := postCert(cred.config("http/1.1"), g.addr, "/renew", map[string]string{"csr": req})
	if err != nil || code != 200 {
		t.Fatalf("renew: %d %v", code, err)
	}
	renewed := nodeCred{cert: keyPair(t, res.Cert, key), ca: cred.ca}
	leaf, _ := x509.ParseCertificate(renewed.cert.Certificate[0])
	if d := time.Until(leaf.NotAfter); d < pki.CertTTL-2*time.Hour || d > pki.CertTTL {
		t.Errorf("renewed cert ttl %v", d)
	}
	g.connect(t, renewed, n.handler())
	waitFor(t, "second tunnel", func() bool { return tunnels() == 2 })
	// 旧トンネル上のストリーム継続中は旧トンネルを維持
	time.Sleep(3 * drainInterval)
	if tunnels() != 2 {
		t.Error("old tunnel closed while a stream is open")
	}
	fmt.Fprintf(stream, "ping\n")
	buf := make([]byte, 128)
	got := ""
	for !strings.Contains(got, "ping") {
		n, err := stream.Read(buf)
		if err != nil {
			t.Fatalf("stream on old tunnel: %v", err)
		}
		got += string(buf[:n])
	}
	stream.Close()
	waitFor(t, "old tunnel drained", func() bool { return tunnels() == 1 })
	if _, err := g.c.GetVM(ctx, "vm-00000001", true); err != nil {
		t.Errorf("request after rotation: %v", err)
	}
}

func TestUnregisteredCertRejected(t *testing.T) {
	g := newTestGateway(t)
	other := newTestGateway(t)
	cred := other.join(t, "n1")
	tc, err := tls.Dial("tcp", g.addr, &tls.Config{InsecureSkipVerify: true, Certificates: []tls.Certificate{cred.cert}, NextProtos: []string{"h2"}})
	if err == nil {
		buf := make([]byte, 1)
		tc.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, err = tc.Read(buf)
		tc.Close()
	}
	if err == nil {
		t.Error("certificate from another CA accepted")
	}
	if len(g.c.Nodes()) != 0 {
		t.Error("node registered")
	}
}

func TestOldNodeAPIRejected(t *testing.T) {
	g := newTestGateway(t)
	cred := g.join(t, "n1")
	defer g.connect(t, cred, (&fakeNode{vms: map[string]VM{}, noAPIVersion: true}).handler())()
	waitFor(t, "node info", func() bool {
		v, _ := g.c.NodeByName("n1")
		return v.Version == "test"
	})
	time.Sleep(100 * time.Millisecond)
	if s := g.status("n1"); s != StatusOffline {
		t.Errorf("status %s, want offline", s)
	}
	if ids := g.c.candidates(CreateRequest{}); len(ids) != 0 {
		t.Errorf("candidates %v", ids)
	}
}

func TestJoinTokenFormat(t *testing.T) {
	g := newTestGateway(t)
	added, _ := g.c.AddNode("n1")
	if _, err := g.c.st.consumeJoin("sbj_wrong."+g.c.ca.Hash(), time.Now()); err == nil {
		t.Error("wrong secret accepted")
	}
	if _, err := g.c.st.consumeJoin(added.Join.Token, time.Now().Add(JoinTokenTTL+time.Minute)); err == nil {
		t.Error("expired token accepted")
	}
	if _, err := g.c.AddNode("n1"); !errors.Is(err, apierr.ErrConflict) {
		t.Errorf("duplicate name: %v", err)
	}
	j, _ := g.c.JoinToken(added.ID)
	if _, err := g.c.st.consumeJoin(added.Join.Token, time.Now()); err == nil {
		t.Error("replaced token accepted")
	}
	if n, err := g.c.st.consumeJoin(j.Token, time.Now()); err != nil || n.ID != added.ID {
		t.Errorf("new token: %v", err)
	}
}

func TestEgress(t *testing.T) {
	g := newTestGateway(t)
	ctx := context.Background()
	n := &fakeNode{vms: map[string]VM{}, free: 8192, echoAddr: echoServer(t)}
	cred := g.join(t, "n1")
	closeTunnel := g.connect(t, cred, n.handler())
	waitFor(t, "online", func() bool { return g.status("n1") == StatusOnline })
	waitFor(t, "egress ca", func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.caCert != ""
	})
	n.mu.Lock()
	inter, err := pki.ParseCertPEM([]byte(n.caCert))
	n.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := inter.CheckSignatureFrom(g.c.egressCA.Cert); err != nil || !inter.IsCA || !inter.MaxPathLenZero {
		t.Errorf("intermediate: ca=%v err=%v", inter.IsCA, err)
	}
	if inter.CheckSignatureFrom(g.c.ca.Cert) == nil {
		t.Error("intermediate signed by the tunnel CA")
	}

	policy := json.RawMessage(`{"rules":[{"host":"*"}]}`)
	v, err := g.c.CreateVM(ctx, CreateRequest{Owner: "bob", Egress: policy}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(n.created[0].Egress) != string(policy) {
		t.Errorf("create request egress: %s", n.created[0].Egress)
	}
	if e, ok := g.c.egress.get(v.ID); !ok || string(e.Policy) != string(policy) {
		t.Errorf("stored egress: %+v %v", e, ok)
	}
	plain, err := g.c.CreateVM(ctx, CreateRequest{Owner: "bob"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := g.c.egress.get(plain.ID); ok {
		t.Error("egress stored for vm without policy")
	}

	// 不正なポリシは保存内容を維持
	if err := g.c.UpdateEgress(ctx, v.ID, json.RawMessage(`{"invalid":true}`)); err == nil {
		t.Error("invalid policy accepted")
	}
	if e, _ := g.c.egress.get(v.ID); string(e.Policy) != string(policy) {
		t.Errorf("policy after failed update: %s", e.Policy)
	}
	updated := json.RawMessage(`{"rules":[{"host":"example.com"}]}`)
	if err := g.c.UpdateEgress(ctx, v.ID, updated); err != nil {
		t.Fatal(err)
	}

	// orchestrator再起動時の再送
	closeTunnel()
	waitFor(t, "offline", func() bool { return g.status("n1") == StatusOffline })
	n.mu.Lock()
	n.egress = nil
	n.caCert = ""
	n.mu.Unlock()
	g.connect(t, cred, n.handler())
	waitFor(t, "resent policy", func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.egress[v.ID] == string(updated) && n.caCert != ""
	})
	n.mu.Lock()
	_, resentPlain := n.egress[plain.ID]
	n.mu.Unlock()
	if resentPlain {
		t.Error("policy sent for vm without policy")
	}

	// ノードで削除済みのVMは索引同期で削除
	n.mu.Lock()
	delete(n.vms, v.ID)
	n.mu.Unlock()
	g.c.syncIndex(ctx, idOf(g, "n1"))
	if _, ok := g.c.egress.get(v.ID); ok {
		t.Error("egress of removed vm kept")
	}

	w, err := g.c.CreateVM(ctx, CreateRequest{Owner: "bob", Egress: policy}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.c.UpdateEgress(ctx, w.ID, json.RawMessage(`null`)); err != nil {
		t.Fatal(err)
	}
	if _, ok := g.c.egress.get(w.ID); ok {
		t.Error("egress kept after null update")
	}
	if err := g.c.UpdateEgress(ctx, w.ID, policy); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	n.vms[w.ID] = VM{ID: w.ID}
	n.mu.Unlock()
	g.c.DeleteVM(ctx, w.ID)
	if _, ok := g.c.egress.get(w.ID); ok {
		t.Error("egress kept after delete")
	}

	reopened, err := openEgressStore(g.c.egress.path)
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.data) != 0 {
		t.Errorf("persisted entries: %v", reopened.data)
	}
}

func TestDeleteOwner(t *testing.T) {
	g := newTestGateway(t)
	ctx := context.Background()
	echo := echoServer(t)
	n1 := &fakeNode{vms: map[string]VM{
		"vm-00000001": {ID: "vm-00000001", Owner: "carol"},
		"vm-00000002": {ID: "vm-00000002", Owner: "dave"},
	}, free: 8192, echoAddr: echo}
	n2 := &fakeNode{vms: map[string]VM{"vm-00000003": {ID: "vm-00000003", Owner: "carol"}}, free: 8192, echoAddr: echo}
	c1, c2 := g.join(t, "n1"), g.join(t, "n2")
	close1 := g.connect(t, c1, n1.handler())
	g.connect(t, c2, n2.handler())
	waitFor(t, "nodes online", func() bool { return g.status("n1") == StatusOnline && g.status("n2") == StatusOnline })
	waitFor(t, "index synced", func() bool {
		_, a := g.c.lookup(g.c.vms, "vm-00000001")
		_, b := g.c.lookup(g.c.vms, "vm-00000003")
		return a && b
	})
	p, err := g.c.CreateEgressPolicy(ctx, "carol", "web", json.RawMessage(`{"rules":[{"host":"*"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := g.c.egress.set("vm-00000001", idOf(g, "n1"), p.ID, p.Policy); err != nil {
		t.Fatal(err)
	}

	if err := g.c.DeleteOwner(ctx, ""); !errors.Is(err, apierr.ErrInvalid) {
		t.Errorf("empty owner: %v", err)
	}
	close1()
	waitFor(t, "n1 offline", func() bool { return g.status("n1") == StatusOffline })
	if err := g.c.DeleteOwner(ctx, "carol"); !errors.Is(err, apierr.ErrUnavailable) {
		t.Errorf("delete with offline node: %v", err)
	}
	if len(n2.vms) != 1 {
		t.Error("deleted while a node is offline")
	}
	g.connect(t, c1, n1.handler())
	waitFor(t, "n1 reconnected", func() bool { return g.status("n1") == StatusOnline })

	if err := g.c.DeleteOwner(ctx, "carol"); err != nil {
		t.Fatal(err)
	}
	if len(n1.vms) != 1 || len(n2.vms) != 0 {
		t.Errorf("vms left: n1=%v n2=%v", n1.vms, n2.vms)
	}
	if g.c.HasOwner("carol") || !g.c.HasOwner("dave") {
		t.Error("HasOwner after delete")
	}
	if _, ok := g.c.egress.get("vm-00000001"); ok {
		t.Error("egress of deleted vm kept")
	}
	if _, err := g.c.GetEgressPolicy("carol", p.ID); !errors.Is(err, apierr.ErrNotFound) {
		t.Errorf("policy of deleted owner: %v", err)
	}
}

func TestEgressPolicies(t *testing.T) {
	g := newTestGateway(t)
	ctx := context.Background()
	n := &fakeNode{vms: map[string]VM{}, free: 8192, echoAddr: echoServer(t)}
	g.connect(t, g.join(t, "n1"), n.handler())
	waitFor(t, "online", func() bool { return g.status("n1") == StatusOnline })

	if _, err := g.c.CreateEgressPolicy(ctx, "bob", "bad", json.RawMessage(`{"rules":[{"host":"invalid"}]}`)); !errors.Is(err, apierr.ErrInvalid) || err.Error() != "invalid egress policy: bad rule" {
		t.Errorf("invalid policy: %v", err)
	}
	if _, err := g.c.CreateEgressPolicy(ctx, "bob", "nocred", json.RawMessage(`{"rules":[],"credentials":{"c":{"header":"X"}}}`)); !errors.Is(err, apierr.ErrInvalid) {
		t.Errorf("credential without value: %v", err)
	}
	p, err := g.c.CreateEgressPolicy(ctx, "bob", "gh", json.RawMessage(`{"rules":[{"host":"api.github.com","credential":"c"}],"credentials":{"c":{"header":"Authorization","value":"secret1"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(p.Policy), "secret1") {
		t.Errorf("credential value returned: %s", p.Policy)
	}
	if _, err := g.c.CreateEgressPolicy(ctx, "bob", "gh", json.RawMessage(`{"rules":[]}`)); !errors.Is(err, apierr.ErrConflict) {
		t.Errorf("duplicate name: %v", err)
	}
	if _, err := g.c.GetEgressPolicy("alice", p.ID); !errors.Is(err, apierr.ErrNotFound) {
		t.Errorf("other owner get: %v", err)
	}
	list := g.c.ListEgressPolicies(func(o string) bool { return o == "bob" }, true)
	if len(list) != 3 || list[0].ID != PresetDenyAll || list[1].ID != PresetAllowWeb || list[2].ID != p.ID {
		t.Errorf("list: %+v", list)
	}

	// 他ユーザのポリシは指定不可
	if _, err := g.c.CreateVM(ctx, CreateRequest{Owner: "alice", EgressPolicy: p.ID}, nil); !errors.Is(err, apierr.ErrInvalid) {
		t.Errorf("create with other owner policy: %v", err)
	}
	if _, err := g.c.CreateVM(ctx, CreateRequest{Owner: "bob", EgressPolicy: p.ID, Egress: json.RawMessage(`{"rules":[]}`)}, nil); !errors.Is(err, apierr.ErrInvalid) {
		t.Errorf("create with egress and egress_policy: %v", err)
	}
	v, err := g.c.CreateVM(ctx, CreateRequest{Owner: "bob", EgressPolicy: p.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(n.created[len(n.created)-1].Egress), "secret1") || v.EgressPolicy != p.ID {
		t.Errorf("create with policy: %s %q", n.created[len(n.created)-1].Egress, v.EgressPolicy)
	}
	w, err := g.c.CreateVM(ctx, CreateRequest{Owner: "bob", EgressPolicy: PresetAllowWeb}, nil)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := g.c.CreateVM(ctx, CreateRequest{Owner: "bob"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	custom, err := g.c.CreateVM(ctx, CreateRequest{Owner: "bob", Egress: json.RawMessage(`{"rules":[]}`)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id, want string
	}{{w.ID, PresetAllowWeb}, {plain.ID, PresetDenyAll}, {custom.ID, PolicyCustom}} {
		if got, _ := g.c.GetVM(ctx, c.id, false); got.EgressPolicy != c.want {
			t.Errorf("%s egress_policy = %q, want %q", c.id, got.EgressPolicy, c.want)
		}
	}

	// 編集は空の値を維持, attach中のVMへ反映
	updated, err := g.c.UpdateEgressPolicy(ctx, "bob", p.ID, "gh2", json.RawMessage(`{"rules":[{"host":"api.github.com","methods":["GET"],"credential":"c"}],"credentials":{"c":{"header":"Authorization"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "gh2" || len(updated.VMs) != 1 || updated.VMs[0] != v.ID {
		t.Errorf("updated: %+v", updated)
	}
	n.mu.Lock()
	sent := n.egress[v.ID]
	n.mu.Unlock()
	if !strings.Contains(sent, "secret1") || !strings.Contains(sent, "GET") {
		t.Errorf("propagated policy: %s", sent)
	}
	if _, err := g.c.UpdateEgressPolicy(ctx, "bob", PresetAllowWeb, "x", json.RawMessage(`{"rules":[]}`)); !errors.Is(err, apierr.ErrConflict) {
		t.Errorf("update preset: %v", err)
	}

	// attach, プリセットへの切替
	if err := g.c.AttachEgressPolicy(ctx, plain.ID, "bob", p.ID); err != nil {
		t.Fatal(err)
	}
	if err := g.c.AttachEgressPolicy(ctx, w.ID, "bob", PresetDenyAll); err != nil {
		t.Fatal(err)
	}
	if got, _ := g.c.GetVM(ctx, w.ID, false); got.EgressPolicy != PresetDenyAll {
		t.Errorf("after attach deny-all: %q", got.EgressPolicy)
	}
	if deny, _ := g.c.GetEgressPolicy("bob", PresetDenyAll); !slices.Contains(deny.VMs, w.ID) || slices.Contains(deny.VMs, plain.ID) {
		t.Errorf("deny-all vms: %v", deny.VMs)
	}
	if deny, _ := g.c.GetEgressPolicy("alice", PresetDenyAll); len(deny.VMs) != 0 {
		t.Errorf("deny-all vms of other owner: %v", deny.VMs)
	}
	n.mu.Lock()
	wSent := n.egress[w.ID]
	n.mu.Unlock()
	if wSent != "null" {
		t.Errorf("deny-all sent: %s", wSent)
	}
	if err := g.c.AttachEgressPolicy(ctx, custom.ID, "alice", p.ID); !errors.Is(err, apierr.ErrInvalid) {
		t.Errorf("attach other owner policy: %v", err)
	}

	// 削除でattach中のVMはDeny all
	if err := g.c.DeleteEgressPolicy(ctx, "alice", p.ID); !errors.Is(err, apierr.ErrNotFound) {
		t.Errorf("other owner delete: %v", err)
	}
	if err := g.c.DeleteEgressPolicy(ctx, "bob", p.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{v.ID, plain.ID} {
		if got, _ := g.c.GetVM(ctx, id, false); got.EgressPolicy != PresetDenyAll {
			t.Errorf("%s after delete: %q", id, got.EgressPolicy)
		}
		n.mu.Lock()
		s := n.egress[id]
		n.mu.Unlock()
		if s != "null" {
			t.Errorf("%s sent after delete: %s", id, s)
		}
	}

	// 所有者名の変更に追従
	q, err := g.c.CreateEgressPolicy(ctx, "bob", "npm", json.RawMessage(`{"rules":[{"host":"registry.npmjs.org"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !g.c.HasOwner("bob") {
		t.Error("HasOwner ignores policies")
	}
	if err := g.c.RenameOwner(ctx, "bob", "robert"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.c.GetEgressPolicy("robert", q.ID); err != nil {
		t.Errorf("policy after owner rename: %v", err)
	}
	reopened, err := openPolicyStore(g.c.policies.path)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(g.c.policies.path); err != nil || st.Mode().Perm() != 0o600 || reopened.data[q.ID].Owner != "robert" {
		t.Errorf("persisted policies: %v %+v", err, reopened.data)
	}
}
