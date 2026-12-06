// gatewayへの参加, mTLSトンネル, 証明書の更新
package node

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// gatewayのサーバ証明書SAN
	serverName      = "sandbox-gateway"
	joinTokenPrefix = "sbj_"
	dialTimeout     = 10 * time.Second
	maxBackoff      = 30 * time.Second
	renewCheck      = time.Hour
	// 発行からこの期間経過で更新
	renewAfter  = 5 * 24 * time.Hour
	pingTimeout = 10 * time.Second
	stateFile   = "node.json"
	// 証明書と秘密鍵を1ファイルで原子的に置換
	credFile = "node.pem"
	caFile   = "ca.pem"
)

type state struct {
	Gateway string `json:"gateway"`
	NodeID  string `json:"node_id"`
	Name    string `json:"name"`
}

type Identity struct {
	dir string
	state
	ca  *x509.CertPool
	log *slog.Logger

	mu   sync.Mutex
	cert tls.Certificate
}

var ErrNotJoined = errors.New("this orchestrator has not joined a gateway, run 'orchestrator join <gateway> <token>' first")

func Load(dir string, log *slog.Logger) (*Identity, error) {
	b, err := os.ReadFile(filepath.Join(dir, stateFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotJoined
	}
	if err != nil {
		return nil, err
	}
	id := &Identity{dir: dir, log: log}
	if err := json.Unmarshal(b, &id.state); err != nil {
		return nil, fmt.Errorf("%s: %w", stateFile, err)
	}
	caPEM, err := os.ReadFile(filepath.Join(dir, caFile))
	if err != nil {
		return nil, err
	}
	id.ca = x509.NewCertPool()
	if !id.ca.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("%s has no certificate", caFile)
	}
	cred, err := os.ReadFile(filepath.Join(dir, credFile))
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(cred, cred)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", credFile, err)
	}
	if time.Now().After(cert.Leaf.NotAfter) {
		return nil, fmt.Errorf("node certificate expired at %s, issue a new join token on the gateway and run 'orchestrator join' again", cert.Leaf.NotAfter.Format(time.RFC3339))
	}
	id.cert = cert
	return id, nil
}

func newKeyAndCSR() (*ecdsa.PrivateKey, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "sandbox-orchestrator"}}, key)
	if err != nil {
		return nil, nil, err
	}
	return key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}), nil
}

func spkiHash(c *x509.Certificate) string {
	sum := sha256.Sum256(c.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:])
}

// 形式: sbj_<秘密値>.<CA公開鍵のSHA-256>
func parseToken(token string) (caHash string, err error) {
	rest, ok := strings.CutPrefix(token, joinTokenPrefix)
	secret, hash, ok2 := strings.Cut(rest, ".")
	if !ok || !ok2 || secret == "" || len(hash) != 64 {
		return "", errors.New("malformed join token, copy the whole token shown on the gateway")
	}
	return hash, nil
}

// サーバ証明書チェーン内のCAをトークンのハッシュで照合
func pinnedConfig(caHash string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		ServerName:         serverName,
		NextProtos:         []string{"http/1.1"},
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			certs := make([]*x509.Certificate, 0, len(raw))
			for _, b := range raw {
				c, err := x509.ParseCertificate(b)
				if err != nil {
					return err
				}
				certs = append(certs, c)
			}
			for _, c := range certs[min(1, len(certs)):] {
				if c.IsCA && spkiHash(c) == caHash {
					pool := x509.NewCertPool()
					pool.AddCert(c)
					_, err := certs[0].Verify(x509.VerifyOptions{Roots: pool, DNSName: serverName})
					return err
				}
			}
			return errors.New("gateway certificate does not match the CA hash in the join token")
		},
	}
}

type certResponse struct {
	NodeID string `json:"node_id"`
	Name   string `json:"name"`
	Cert   string `json:"cert"`
	CA     string `json:"ca"`
	Error  string `json:"error"`
}

func post(ctx context.Context, cfg *tls.Config, gateway, path string, body any) (certResponse, error) {
	b, _ := json.Marshal(body)
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg}}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+gateway+path, bytes.NewReader(b))
	if err != nil {
		return certResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return certResponse{}, err
	}
	defer res.Body.Close()
	var out certResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil {
		return certResponse{}, fmt.Errorf("gateway returned HTTP %d", res.StatusCode)
	}
	if res.StatusCode != http.StatusOK {
		return certResponse{}, fmt.Errorf("gateway returned HTTP %d: %s", res.StatusCode, out.Error)
	}
	return out, nil
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func credPEM(certPEM string, key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return append([]byte(certPEM), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})...), nil
}

// 既存の参加情報は上書き
func Join(ctx context.Context, dir, gateway, token string) (*Identity, error) {
	caHash, err := parseToken(token)
	if err != nil {
		return nil, err
	}
	if _, _, err := net.SplitHostPort(gateway); err != nil {
		return nil, fmt.Errorf("gateway must be host:port: %w", err)
	}
	key, csr, err := newKeyAndCSR()
	if err != nil {
		return nil, err
	}
	res, err := post(ctx, pinnedConfig(caHash), gateway, "/join", map[string]string{"token": token, "csr": string(csr)})
	if err != nil {
		return nil, err
	}
	b, _ := pem.Decode([]byte(res.CA))
	if b == nil {
		return nil, errors.New("gateway returned no CA certificate")
	}
	caCert, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return nil, err
	}
	if spkiHash(caCert) != caHash {
		return nil, errors.New("CA certificate from the gateway does not match the join token")
	}
	cred, err := credPEM(res.Cert, key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(dir, caFile), []byte(res.CA), 0o644); err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(dir, credFile), cred, 0o600); err != nil {
		return nil, err
	}
	st, _ := json.MarshalIndent(state{Gateway: gateway, NodeID: res.NodeID, Name: res.Name}, "", "  ")
	if err := writeAtomic(filepath.Join(dir, stateFile), st, 0o600); err != nil {
		return nil, err
	}
	return Load(dir, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func (id *Identity) certificate() tls.Certificate {
	id.mu.Lock()
	defer id.mu.Unlock()
	return id.cert
}

func (id *Identity) clientConfig(proto string) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		ServerName:   serverName,
		RootCAs:      id.ca,
		Certificates: []tls.Certificate{id.certificate()},
		NextProtos:   []string{proto},
	}
}

func (id *Identity) needsRenew(now time.Time) bool {
	leaf := id.certificate().Leaf
	return now.Sub(leaf.NotBefore) >= renewAfter || leaf.NotAfter.Sub(now) < leaf.NotAfter.Sub(leaf.NotBefore)/4
}

func (id *Identity) renew(ctx context.Context) error {
	key, csr, err := newKeyAndCSR()
	if err != nil {
		return err
	}
	res, err := post(ctx, id.clientConfig("http/1.1"), id.Gateway, "/renew", map[string]string{"csr": string(csr)})
	if err != nil {
		return err
	}
	cred, err := credPEM(res.Cert, key)
	if err != nil {
		return err
	}
	cert, err := tls.X509KeyPair(cred, cred)
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(id.dir, credFile), cred, 0o600); err != nil {
		return err
	}
	id.mu.Lock()
	id.cert = cert
	id.mu.Unlock()
	id.log.Info("node certificate renewed", "expires_at", cert.Leaf.NotAfter)
	return nil
}

// 更新ごとにトンネル追加, 旧トンネルはgateway側で切断
func (id *Identity) Run(ctx context.Context, h http.Handler) error {
	var gen atomic.Int64
	spawn := func() {
		g := gen.Add(1)
		go id.tunnelLoop(ctx, g, &gen, h)
	}
	spawn()
	t := time.NewTicker(renewCheck)
	defer t.Stop()
	for {
		if id.needsRenew(time.Now()) {
			if err := id.renew(ctx); err != nil {
				id.log.Warn("certificate renewal failed", "err", err, "expires_at", id.certificate().Leaf.NotAfter)
			} else {
				spawn()
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (id *Identity) tunnelLoop(ctx context.Context, g int64, gen *atomic.Int64, h http.Handler) {
	backoff := time.Second
	for ctx.Err() == nil && gen.Load() == g {
		start := time.Now()
		err := id.serveTunnel(ctx, h)
		if ctx.Err() != nil || gen.Load() != g {
			return
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		id.log.Warn("tunnel to gateway closed, reconnecting", "gateway", id.Gateway, "err", err, "retry_in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (id *Identity) serveTunnel(ctx context.Context, h http.Handler) error {
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}, Config: id.clientConfig("h2")}
	c, err := d.DialContext(ctx, "tcp", id.Gateway)
	if err != nil {
		return err
	}
	tc := c.(*tls.Conn)
	if p := tc.ConnectionState().NegotiatedProtocol; p != "h2" {
		tc.Close()
		return fmt.Errorf("gateway negotiated %q instead of h2", p)
	}
	id.log.Info("tunnel to gateway established", "gateway", id.Gateway, "node", id.NodeID)
	ln := &oneConnListener{conn: tc, done: make(chan struct{})}
	srv := &http.Server{
		Handler: h,
		HTTP2:   &http.HTTP2Config{SendPingTimeout: pingTimeout, PingTimeout: pingTimeout},
		ConnState: func(_ net.Conn, s http.ConnState) {
			if s == http.StateClosed || s == http.StateHijacked {
				ln.Close()
			}
		},
	}
	stop := context.AfterFunc(ctx, func() { tc.Close() })
	defer stop()
	srv.Serve(ln)
	return errors.New("connection closed")
}

// 1接続のみ受付, 接続終了でAccept終了
type oneConnListener struct {
	mu   sync.Mutex
	conn net.Conn
	done chan struct{}
	once sync.Once
}

func (l *oneConnListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	c := l.conn
	l.conn = nil
	l.mu.Unlock()
	if c != nil {
		return c, nil
	}
	<-l.done
	return nil, net.ErrClosed
}

func (l *oneConnListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *oneConnListener) Addr() net.Addr { return &net.TCPAddr{} }
