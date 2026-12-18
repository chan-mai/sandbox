package egress

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// ルートCAとノードの中間CA
func testCA(t *testing.T) (rootPEM, interPEM, keyPEM []byte) {
	t.Helper()
	now := time.Now()
	rootKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rootTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "root"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, MaxPathLen: 1, KeyUsage: x509.KeyUsageCertSign}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := x509.ParseCertificate(rootDER)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	interTmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "node"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign}
	interDER, err := x509.CreateCertificate(rand.Reader, interTmpl, root, &key.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: interDER}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
}

type upstreamRequest struct {
	host, path, auth, proto string
}

type testEnv struct {
	p        *Proxy
	rootPool *x509.CertPool
	upPool   *x509.CertPool
	logFile  string
	mu       sync.Mutex
	seen     []upstreamRequest
	allowed  []string
	release  chan struct{}
}

func (e *testEnv) requests() []upstreamRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]upstreamRequest(nil), e.seen...)
}

// 全宛先をローカルのTLSサーバへ接続
func newTestEnv(t *testing.T, policy string) *testEnv {
	t.Helper()
	env := &testEnv{logFile: filepath.Join(t.TempDir(), "egress.log"), release: make(chan struct{})}
	up := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.mu.Lock()
		env.seen = append(env.seen, upstreamRequest{host: r.Host, path: r.URL.Path, auth: r.Header.Get("Authorization"), proto: r.Proto})
		env.mu.Unlock()
		switch r.URL.Path {
		case "/ws":
			if r.Header.Get("Upgrade") != "websocket" {
				http.Error(w, "upgrade required", http.StatusBadRequest)
				return
			}
			conn, rw, err := http.NewResponseController(w).Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
			rw.Flush()
			io.Copy(conn, rw)
		case "/stream":
			io.WriteString(w, "first\n")
			http.NewResponseController(w).Flush()
			select {
			case <-env.release:
			case <-time.After(5 * time.Second):
			}
			io.WriteString(w, "second\n")
		default:
			io.WriteString(w, "upstream ok")
		}
	}))
	up.EnableHTTP2 = true
	up.StartTLS()
	t.Cleanup(up.Close)
	env.upPool = x509.NewCertPool()
	env.upPool.AddCert(up.Certificate())

	dnsUp := fakeDNS(t)
	p := NewProxy(slog.New(slog.NewTextHandler(io.Discard, nil)), dnsUp)
	p.dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, up.Listener.Addr().String())
	}
	p.transport.TLSClientConfig = &tls.Config{RootCAs: env.upPool, ServerName: "example.com"}
	p.nft = func(_, script string) error {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.allowed = append(env.allowed, script)
		return nil
	}
	rootPEM, interPEM, keyPEM := testCA(t)
	if err := p.SetCA(interPEM, keyPEM); err != nil {
		t.Fatal(err)
	}
	env.rootPool = x509.NewCertPool()
	env.rootPool.AppendCertsFromPEM(rootPEM)
	lo := netip.MustParseAddr("127.0.0.1")
	if err := p.SetNetwork("vm-00000001", VMNetwork{HostAddr: lo, PeerAddr: lo, LogFile: env.logFile}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if policy != "" {
		if err := p.SetPolicy("vm-00000001", mustPolicy(t, policy)); err != nil {
			t.Fatal(err)
		}
	}
	env.p = p
	return env
}

// 192.0.2.1を返すDNSサーバ
func fakeDNS(t *testing.T) string {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(buf[:n]) != nil {
				continue
			}
			m.Header.Response = true
			m.Answers = []dnsmessage.Resource{{
				Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
				Body:   &dnsmessage.AResource{A: [4]byte{192, 0, 2, 1}},
			}}
			out, _ := m.Pack()
			pc.WriteTo(out, addr)
		}
	}()
	return pc.LocalAddr().String()
}

func (e *testEnv) client(serverName string, pool *x509.CertPool, h2 bool) *http.Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:15443")
		},
		TLSClientConfig:   &tls.Config{ServerName: serverName, RootCAs: pool},
		ForceAttemptHTTP2: h2,
	}
	if !h2 {
		tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	}
	return &http.Client{Transport: tr, Timeout: 5 * time.Second}
}

func do(t *testing.T, c *http.Client, method, url, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	res, err := c.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestProxyInspect(t *testing.T) {
	env := newTestEnv(t, examplePolicy)
	for _, h2 := range []bool{false, true} {
		c := env.client("api.github.com", env.rootPool, h2)
		if code, body := do(t, c, "GET", "https://api.github.com/repos/other/x", ""); code != 200 || body != "upstream ok" {
			t.Fatalf("h2=%v read: %d %s", h2, code, body)
		}
		if code, _ := do(t, c, "POST", "https://api.github.com/repos/other/x/issues", "{}"); code != 403 {
			t.Errorf("h2=%v write other org: %d", h2, code)
		}
		if code, _ := do(t, c, "POST", "https://api.github.com/repos/my-org/x/issues", "{}"); code != 200 {
			t.Errorf("h2=%v write own org: %d", h2, code)
		}
		if code, _ := do(t, c, "POST", "https://api.github.com/graphql", `{"query":"mutation { x }"}`); code != 403 {
			t.Errorf("h2=%v graphql mutation: %d", h2, code)
		}
		if code, _ := do(t, c, "POST", "https://api.github.com/graphql", `{"query":"query { x }"}`); code != 200 {
			t.Errorf("h2=%v graphql query: %d", h2, code)
		}
	}
	reqs := env.requests()
	if len(reqs) != 6 {
		t.Fatalf("upstream requests: %+v", reqs)
	}
	for _, r := range reqs {
		if r.auth != "Bearer secret" || r.host != "api.github.com" {
			t.Errorf("upstream request: %+v", r)
		}
	}
	logs := waitLogs(t, env.logFile, 10)
	var allow, deny int
	for _, e := range logs {
		if strings.Contains(e.Reason+e.Credential+e.Path, "secret") {
			t.Errorf("credential value logged: %+v", e)
		}
		switch e.Decision {
		case "allow":
			allow++
			if e.Credential != "github" {
				t.Errorf("allow entry without credential: %+v", e)
			}
		case "deny":
			deny++
		}
	}
	if allow != 6 || deny != 4 {
		t.Errorf("log entries allow=%d deny=%d: %+v", allow, deny, logs)
	}
}

// 許可時の記録は応答送信後
func waitLogs(t *testing.T, path string, n int) []LogEntry {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		logs, err := ReadLogs(path, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(logs) >= n || time.Now().After(deadline) {
			return logs
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestProxyWebSocketAndStreaming(t *testing.T) {
	env := newTestEnv(t, examplePolicy)
	conn, err := tls.Dial("tcp", "127.0.0.1:15443", &tls.Config{ServerName: "api.github.com", RootCAs: env.rootPool, NextProtos: []string{"http/1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(conn, "GET /ws HTTP/1.1\r\nHost: api.github.com\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, nil)
	if err != nil || res.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade: %v %+v", err, res)
	}
	io.WriteString(conn, "ping")
	buf := make([]byte, 4)
	if _, err := io.ReadFull(br, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("websocket echo: %q %v", buf, err)
	}

	// 上流の応答完了前に1行目を受信
	for _, h2 := range []bool{false, true} {
		res, err := env.client("api.github.com", env.rootPool, h2).Get("https://api.github.com/stream")
		if err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(res.Body).ReadString('\n')
		if err != nil || line != "first\n" {
			t.Fatalf("h2=%v first chunk: %q %v", h2, line, err)
		}
		env.release <- struct{}{}
		res.Body.Close()
	}
	for _, r := range env.requests() {
		if r.auth != "Bearer secret" {
			t.Errorf("upstream request without credential: %+v", r)
		}
	}
}

func TestProxySpliceAndDeny(t *testing.T) {
	env := newTestEnv(t, `{"rules":[{"host":"example.com"},{"host":"api.github.com","credential":"c"}],"credentials":{"c":{"header":"Authorization","value":"x"}}}`)
	// 中継時は上流の証明書をそのまま検証
	if code, body := do(t, env.client("example.com", env.upPool, false), "GET", "https://example.com/", ""); code != 200 || body != "upstream ok" {
		t.Errorf("splice: %d %s", code, body)
	}
	if code, _ := do(t, env.client("evil.example", env.rootPool, false), "GET", "https://evil.example/", ""); code != 0 {
		t.Errorf("denied host: %d", code)
	}
	// SNIとHostヘッダの不一致
	if code, _ := do(t, env.client("api.github.com", env.rootPool, false), "GET", "https://evil.example/", ""); code != http.StatusMisdirectedRequest {
		t.Errorf("host mismatch: %d", code)
	}
	if code, _ := do(t, env.client("api.github.com", env.rootPool, false), "GET", "https://api.github.com/a/../b", ""); code != 403 {
		t.Errorf("dot segments: %d", code)
	}
}

func TestProxyTLSWithoutSNI(t *testing.T) {
	env := newTestEnv(t, `{"rules":[{"host":"203.0.113.0/24","methods":["GET"]}]}`)
	// IPアドレス宛てはconntrackの元の宛先で判定
	env.p.origDst = func(_ string, _ netip.AddrPort) (netip.Addr, error) { return netip.MustParseAddr("203.0.113.5"), nil }
	if code, body := do(t, env.client("203.0.113.5", env.rootPool, false), "GET", "https://203.0.113.5/", ""); code != 200 || body != "upstream ok" {
		t.Errorf("cidr: %d %s", code, body)
	}
	env.p.origDst = func(_ string, _ netip.AddrPort) (netip.Addr, error) { return netip.MustParseAddr("198.51.100.1"), nil }
	if code, _ := do(t, env.client("198.51.100.1", env.rootPool, false), "GET", "https://198.51.100.1/", ""); code != 0 {
		t.Errorf("outside cidr: %d", code)
	}
}

func TestProxyNoPolicy(t *testing.T) {
	env := newTestEnv(t, "")
	if code, _ := do(t, env.client("example.com", env.upPool, false), "GET", "https://example.com/", ""); code != 0 {
		t.Errorf("tls without policy: %d", code)
	}
	res, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://127.0.0.1:15080/")
	if err != nil || res.StatusCode != 403 {
		t.Errorf("http without policy: %v %v", res, err)
	}
	if rc := query(t, "example.com."); rc != dnsmessage.RCodeNameError {
		t.Errorf("dns without policy: %v", rc)
	}
	if len(env.requests()) != 0 {
		t.Error("request reached upstream")
	}
}

func query(t *testing.T, name string) dnsmessage.RCode {
	t.Helper()
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 7, RecursionDesired: true})
	b.StartQuestions()
	b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET})
	msg, _ := b.Finish()
	c, err := net.Dial("udp4", "127.0.0.1:15053")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write(msg)
	buf := make([]byte, 1500)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	var m dnsmessage.Message
	if err := m.Unpack(buf[:n]); err != nil || m.Header.ID != 7 {
		t.Fatalf("dns response: %v", err)
	}
	return m.Header.RCode
}

func TestProxyDNS(t *testing.T) {
	env := newTestEnv(t, examplePolicy)
	if rc := query(t, "example.com."); rc != dnsmessage.RCodeNameError {
		t.Errorf("denied name: %v", rc)
	}
	if rc := query(t, "API.GitHub.com."); rc != dnsmessage.RCodeSuccess {
		t.Errorf("allowed name: %v", rc)
	}
	// 文書用アドレスは公開アドレス扱い
	if rc := query(t, "db.example.com."); rc != dnsmessage.RCodeSuccess {
		t.Errorf("tcp rule name: %v", rc)
	}
	if rc := query(t, "time.example.com."); rc != dnsmessage.RCodeSuccess {
		t.Errorf("udp rule name: %v", rc)
	}
	env.mu.Lock()
	allowed := strings.Join(env.allowed, "")
	env.mu.Unlock()
	for _, want := range []string{
		"add element ip sandbox p1_r5 { 192.0.2.1 timeout 3600s }",
		"add element ip sandbox p1_r6 { 192.0.2.1 timeout 3600s }",
		"add element ip sandbox p1_r7 { 192.0.2.1 timeout 3600s }",
		"destroy element ip sandbox p1_r5 { 192.0.2.1 }",
	} {
		if !strings.Contains(allowed, want) {
			t.Errorf("missing %q in\n%s", want, allowed)
		}
	}
}

func TestProxyHTTP(t *testing.T) {
	env := newTestEnv(t, `{"rules":[{"host":"api.github.com","credential":"c"}],"credentials":{"c":{"header":"Authorization","value":"x"}}}`)
	req, _ := http.NewRequest("GET", "http://127.0.0.1:15080/", nil)
	req.Host = "api.github.com"
	res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	// 平文ではクレデンシャル付きの規則に不一致
	if res.StatusCode != 403 || len(env.requests()) != 0 {
		t.Errorf("credential over http: %d", res.StatusCode)
	}
}

func TestProxyDeny(t *testing.T) {
	env := newTestEnv(t, `{"rules":[{"host":"blocked.example","action":"deny"},{"host":"api.github.com","methods":["DELETE"],"action":"deny"},{"host":"*"}]}`)
	if rc := query(t, "blocked.example."); rc != dnsmessage.RCodeNameError {
		t.Errorf("denied name: %v", rc)
	}
	if rc := query(t, "api.github.com."); rc != dnsmessage.RCodeSuccess {
		t.Errorf("conditionally denied name: %v", rc)
	}
	// 上流はTLSのみ受付, GETは上流の400
	for method, want := range map[string]int{"DELETE": 403, "GET": 400} {
		req, _ := http.NewRequest(method, "http://127.0.0.1:15080/", nil)
		req.Host = "api.github.com"
		res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("%s: %d, want %d", method, res.StatusCode, want)
		}
	}
	logs, err := ReadLogs(env.logFile, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range logs {
		found = found || e.Method == "DELETE" && e.Reason == "denied by rule"
	}
	if !found {
		t.Errorf("deny log missing: %+v", logs)
	}
}

func TestBlockedAddr(t *testing.T) {
	for a, want := range map[string]bool{
		"10.1.2.3": true, "169.254.169.254": true, "172.16.0.1": true, "127.0.0.1": true,
		"8.8.8.8": false, "::1": true, "fd00::1": true, "2606:4700::1111": false, "::ffff:10.0.0.1": true,
	} {
		if got := blockedAddr(netip.MustParseAddr(a)); got != want {
			t.Errorf("%s: %v", a, got)
		}
	}
}
