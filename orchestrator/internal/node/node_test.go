package node

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gatewayの参加, 更新, トンネル受付の模擬
type fakeGateway struct {
	caCert *x509.Certificate
	caKey  *ecdsa.PrivateKey
	addr   string
	token  string
	ttl    time.Duration
	conns  chan *tls.Conn
}

func (g *fakeGateway) sign(t *testing.T, pub any, cn string, usage x509.ExtKeyUsage, dns []string, ttl time.Duration) []byte {
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn}, DNSNames: dns, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(ttl), ExtKeyUsage: []x509.ExtKeyUsage{usage}, KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, g.caCert, pub, g.caKey)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func newFakeGateway(t *testing.T) *fakeGateway {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "ca"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	ca, _ := x509.ParseCertificate(der)
	g := &fakeGateway{caCert: ca, caKey: key, ttl: time.Hour, conns: make(chan *tls.Conn, 4)}
	g.token = "sbj_secret." + spkiHash(ca)

	srvKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	srvDER := g.sign(t, &srvKey.PublicKey, serverName, x509.ExtKeyUsageServerAuth, []string{serverName}, time.Hour)
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	cfg := &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{srvDER, ca.Raw}, PrivateKey: srvKey}},
		ClientAuth:   tls.VerifyClientCertIfGiven,
		ClientCAs:    pool,
		NextProtos:   []string{"h2", "http/1.1"},
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	g.addr = ln.Addr().String()
	mux := http.NewServeMux()
	issue := func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Token, CSR string }
		json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path == "/join" && req.Token != g.token {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":"join token is invalid or expired"}`))
			return
		}
		if r.URL.Path == "/renew" && (r.TLS == nil || len(r.TLS.PeerCertificates) == 0) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, _ := pem.Decode([]byte(req.CSR))
		csr, _ := x509.ParseCertificateRequest(b.Bytes)
		der := g.sign(t, csr.PublicKey, "node-00000001", x509.ExtKeyUsageClientAuth, nil, g.ttl)
		json.NewEncoder(w).Encode(map[string]string{
			"node_id": "node-00000001", "name": "n1",
			"cert": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
			"ca":   string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw})),
		})
	}
	mux.HandleFunc("POST /join", issue)
	mux.HandleFunc("POST /renew", issue)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			tc := c.(*tls.Conn)
			if err := tc.Handshake(); err != nil {
				tc.Close()
				continue
			}
			if tc.ConnectionState().NegotiatedProtocol == "h2" {
				g.conns <- tc
				continue
			}
			go (&http.Server{Handler: mux}).Serve(&oneConnListener{conn: tc, done: make(chan struct{})})
		}
	}()
	return g
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestParseToken(t *testing.T) {
	hash := strings.Repeat("a", 64)
	if h, err := parseToken("sbj_x." + hash); err != nil || h != hash {
		t.Errorf("valid token: %q %v", h, err)
	}
	for _, bad := range []string{"", "sbj_x", "sbx_x." + hash, "sbj_." + hash, "sbj_x.abc"} {
		if _, err := parseToken(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestJoinRenewAndTunnel(t *testing.T) {
	g := newFakeGateway(t)
	dir := filepath.Join(t.TempDir(), "node")
	ctx := context.Background()
	if _, err := Load(dir, quiet()); err != ErrNotJoined {
		t.Errorf("load before join: %v", err)
	}
	other := "sbj_secret." + strings.Repeat("0", 64)
	if _, err := Join(ctx, dir, g.addr, other); err == nil || !strings.Contains(err.Error(), "CA hash") {
		t.Errorf("join with wrong CA hash: %v", err)
	}
	if _, err := Join(ctx, dir, g.addr, "sbj_wrong."+spkiHash(g.caCert)); err == nil || !strings.Contains(err.Error(), "invalid or expired") {
		t.Errorf("join with wrong secret: %v", err)
	}
	id, err := Join(ctx, dir, g.addr, g.token)
	if err != nil {
		t.Fatal(err)
	}
	if id.NodeID != "node-00000001" || id.Name != "n1" || id.Gateway != g.addr {
		t.Errorf("identity %+v", id.state)
	}
	if fi, _ := os.Stat(filepath.Join(dir, credFile)); fi.Mode().Perm() != 0o600 {
		t.Errorf("credential mode %v", fi.Mode().Perm())
	}
	id, err = Load(dir, quiet())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if id.needsRenew(now) {
		t.Error("fresh certificate needs renewal")
	}
	if !id.needsRenew(now.Add(50 * time.Minute)) {
		t.Error("certificate near expiry does not need renewal")
	}
	before := id.certificate().Leaf.SerialNumber
	if err := id.renew(ctx); err != nil {
		t.Fatal(err)
	}
	if id.certificate().Leaf.SerialNumber.Cmp(before) == 0 {
		t.Error("certificate not replaced")
	}
	reloaded, err := Load(dir, quiet())
	if err != nil || reloaded.certificate().Leaf.SerialNumber.Cmp(id.certificate().Leaf.SerialNumber) != 0 {
		t.Errorf("renewed certificate not persisted: %v", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, r.Proto+" "+r.URL.Path) })
	go id.Run(runCtx, h)
	var tc *tls.Conn
	select {
	case tc = <-g.conns:
	case <-time.After(5 * time.Second):
		t.Fatal("no tunnel")
	}
	if cn := tc.ConnectionState().PeerCertificates[0].Subject.CommonName; cn != "node-00000001" {
		t.Errorf("tunnel client cert cn %q", cn)
	}
	tr := &http.Transport{DialTLSContext: func(context.Context, string, string) (net.Conn, error) { return tc, nil }}
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetHTTP2(true)
	cc, err := tr.NewClientConn(ctx, "https", "node:443")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", "https://node/v1/node", nil)
	res, err := cc.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	if string(body) != "HTTP/2.0 /v1/node" {
		t.Errorf("tunnel response %q", body)
	}
	tc.Close()
	select {
	case <-g.conns:
	case <-time.After(5 * time.Second):
		t.Fatal("no reconnect")
	}
}
