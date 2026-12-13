package cluster

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chan-mai/sandbox/gateway/internal/apierr"
)

const (
	handshakeTimeout = 10 * time.Second
	drainInterval    = time.Second
	pingTimeout      = 10 * time.Second
)

type tunnel struct {
	cc          *http.ClientConn
	conn        *tls.Conn
	connectedAt time.Time
	expiresAt   time.Time
	closeOnce   sync.Once
}

func (t *tunnel) close() {
	t.closeOnce.Do(func() {
		t.cc.Close()
		t.conn.Close()
	})
}

func (c *Cluster) tlsConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return c.ca.ServerCertificate(time.Now())
		},
		ClientAuth: tls.VerifyClientCertIfGiven,
		ClientCAs:  c.ca.Pool,
		NextProtos: []string{"h2", "http/1.1"},
	}
}

// h2: ノードのトンネル, http/1.1: 参加と証明書更新
func (c *Cluster) ServeTunnels(ctx context.Context, ln net.Listener) error {
	cfg := c.tlsConfig()
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	for {
		raw, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		go c.handleConn(ctx, tls.Server(raw, cfg))
	}
}

func (c *Cluster) handleConn(ctx context.Context, tc *tls.Conn) {
	tc.SetDeadline(time.Now().Add(handshakeTimeout))
	if err := tc.HandshakeContext(ctx); err != nil {
		c.log.Warn("tunnel handshake failed", "remote", tc.RemoteAddr(), "err", err)
		tc.Close()
		return
	}
	tc.SetDeadline(time.Time{})
	st := tc.ConnectionState()
	if st.NegotiatedProtocol == "h2" && len(st.PeerCertificates) > 0 {
		c.attach(ctx, tc, st.PeerCertificates[0])
		return
	}
	ln := &oneConnListener{conn: tc, done: make(chan struct{})}
	srv := &http.Server{
		Handler:           c.enrollHandler(),
		ReadHeaderTimeout: handshakeTimeout,
		IdleTimeout:       handshakeTimeout,
		ConnState: func(_ net.Conn, s http.ConnState) {
			if s == http.StateClosed || s == http.StateHijacked {
				ln.Close()
			}
		},
	}
	srv.Serve(ln)
}

func (c *Cluster) attach(ctx context.Context, tc *tls.Conn, leaf *x509.Certificate) {
	id := leaf.Subject.CommonName
	c.mu.Lock()
	_, ok := c.nodes[id]
	c.mu.Unlock()
	if !ok {
		c.log.Warn("tunnel from unregistered node rejected", "node", id, "remote", tc.RemoteAddr())
		tc.Close()
		return
	}
	var used bool
	tr := &http.Transport{
		DialTLSContext: func(context.Context, string, string) (net.Conn, error) {
			if used {
				return nil, errors.New("tunnel connection already used")
			}
			used = true
			return tc, nil
		},
		HTTP2: &http.HTTP2Config{SendPingTimeout: pingTimeout, PingTimeout: pingTimeout},
	}
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetHTTP2(true)
	cc, err := tr.NewClientConn(ctx, "https", id+":443")
	if err != nil {
		c.log.Warn("tunnel setup failed", "node", id, "err", err)
		tc.Close()
		return
	}
	t := &tunnel{cc: cc, conn: tc, connectedAt: time.Now(), expiresAt: leaf.NotAfter}
	info, err := c.fetchInfo(ctx, t, id)
	if err != nil {
		c.log.Warn("node info failed, closing tunnel", "node", id, "err", err)
		t.close()
		return
	}
	c.mu.Lock()
	n, ok := c.nodes[id]
	if !ok {
		c.mu.Unlock()
		t.close()
		return
	}
	n.info, n.lastSeen = &info, time.Now()
	c.mu.Unlock()
	c.noteConnected(id, info)
	if info.APIVersion < minNodeAPIVersion {
		// 切断前に更新を指示
		if !c.maybeUpdate(ctx, t, id, info) {
			c.log.Error("node rejected, upgrade the orchestrator to the gateway release", "node", id, "name", n.Name,
				"version", info.Version, "api_version", info.APIVersion, "required_api_version", minNodeAPIVersion)
		}
		t.close()
		return
	}
	c.mu.Lock()
	if _, ok := c.nodes[id]; !ok {
		c.mu.Unlock()
		t.close()
		return
	}
	old := slices.Clone(n.tunnels)
	n.tunnels = append(n.tunnels, t)
	c.mu.Unlock()
	c.log.Info("node connected", "node", id, "name", n.Name, "remote", tc.RemoteAddr(), "cert_expires_at", leaf.NotAfter,
		"version", info.Version, "api_version", info.APIVersion)
	for _, o := range old {
		go c.drain(id, o)
	}
	go c.watch(id, t)
	// 索引同期後, 削除済みVMの分を除いて再送
	if c.syncIndex(ctx, id) {
		c.syncEgress(ctx, id)
	}
}

// 証明書の期限または切断まで
func (c *Cluster) watch(id string, t *tunnel) {
	timer := time.NewTimer(time.Until(t.expiresAt))
	defer timer.Stop()
	tick := time.NewTicker(drainInterval)
	defer tick.Stop()
	for t.cc.Err() == nil {
		select {
		case <-timer.C:
			c.log.Info("tunnel certificate expired", "node", id)
			t.close()
		case <-tick.C:
		}
	}
	t.close()
	c.mu.Lock()
	if n, ok := c.nodes[id]; ok {
		n.tunnels = slices.DeleteFunc(n.tunnels, func(o *tunnel) bool { return o == t })
		if len(n.tunnels) == 0 {
			c.log.Warn("node disconnected", "node", id, "name", n.Name)
		}
	}
	c.mu.Unlock()
}

// 新しいトンネル接続後, 処理中の要求の完了で切断
func (c *Cluster) drain(id string, t *tunnel) {
	tick := time.NewTicker(drainInterval)
	defer tick.Stop()
	for range tick.C {
		if t.cc.Err() != nil || t.cc.InFlight() == 0 || time.Now().After(t.expiresAt) {
			c.log.Info("old tunnel closed", "node", id)
			t.close()
			return
		}
	}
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

func (l *oneConnListener) Addr() net.Addr { return tunnelAddr{} }

type joinRequest struct {
	Token string `json:"token"`
	CSR   string `json:"csr"`
}

type certResponse struct {
	NodeID string `json:"node_id"`
	Name   string `json:"name"`
	Cert   string `json:"cert"`
	CA     string `json:"ca"`
}

func (c *Cluster) enrollHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /join", func(w http.ResponseWriter, r *http.Request) {
		var req joinRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		n, err := c.st.consumeJoin(req.Token, time.Now())
		if err != nil {
			c.log.Warn("join rejected", "remote", r.RemoteAddr, "err", err)
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
		c.respondCert(w, n, req.CSR)
		c.log.Info("node joined", "node", n.ID, "name", n.Name)
	})
	mux.HandleFunc("POST /renew", func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			writeError(w, http.StatusUnauthorized, "client certificate is required")
			return
		}
		var req joinRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		id := r.TLS.PeerCertificates[0].Subject.CommonName
		c.mu.Lock()
		n, ok := c.nodes[id]
		c.mu.Unlock()
		if !ok {
			writeError(w, http.StatusUnauthorized, "node is not registered")
			return
		}
		c.respondCert(w, n.Node, req.CSR)
		c.log.Info("node certificate renewed", "node", id)
	})
	return mux
}

func (c *Cluster) respondCert(w http.ResponseWriter, n Node, csr string) {
	cert, err := c.ca.SignNode([]byte(csr), n.ID, time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid certificate request: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(certResponse{NodeID: n.ID, Name: n.Name, Cert: string(cert), CA: string(c.ca.PEM())})
}

func writeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func (c *Cluster) view(n *node) NodeView {
	v := NodeView{ID: n.ID, Name: n.Name, CreatedAt: n.CreatedAt, Status: StatusPending}
	if !n.lastSeen.IsZero() {
		t := n.lastSeen.UTC()
		v.LastSeenAt = &t
		v.Status = StatusOffline
	}
	if t := n.current(); t != nil {
		v.Status = StatusOnline
		at, exp := t.connectedAt.UTC(), t.expiresAt.UTC()
		v.ConnectedAt, v.CertExpiresAt = &at, &exp
		v.Address = t.conn.RemoteAddr().String()
	}
	if n.info != nil {
		v.Version = n.info.Version
		cp := n.info.Capacity
		v.Capacity = &cp
	}
	return v
}

func (c *Cluster) Nodes() []NodeView {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []NodeView{}
	for _, n := range c.nodes {
		out = append(out, c.view(n))
	}
	slices.SortFunc(out, func(a, b NodeView) int { return strings.Compare(a.Name, b.Name) })
	return out
}

type JoinToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	Command   string    `json:"command"`
}

func (c *Cluster) joinToken(id string) (JoinToken, error) {
	token, exp, err := c.st.issueJoin(id, c.ca.Hash(), time.Now())
	if err != nil {
		return JoinToken{}, err
	}
	return JoinToken{Token: token, ExpiresAt: exp, Command: fmt.Sprintf("sudo orchestrator join %s %s", c.advertise, token)}, nil
}

type AddedNode struct {
	NodeView
	Join JoinToken `json:"join"`
}

func (c *Cluster) AddNode(name string) (AddedNode, error) {
	n, err := c.st.add(name, time.Now())
	if err != nil {
		return AddedNode{}, err
	}
	nd := &node{Node: n}
	c.mu.Lock()
	c.nodes[n.ID] = nd
	view := c.view(nd)
	c.mu.Unlock()
	j, err := c.joinToken(n.ID)
	if err != nil {
		return AddedNode{}, err
	}
	return AddedNode{NodeView: view, Join: j}, nil
}

// 期限切れ証明書のノードの再参加用
func (c *Cluster) JoinToken(id string) (JoinToken, error) {
	return c.joinToken(id)
}

func (c *Cluster) NodeByName(name string) (NodeView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, n := range c.nodes {
		if n.Name == name {
			return c.view(n), nil
		}
	}
	return NodeView{}, apierr.ErrNotFound
}

// VMとスナップショットはノード上に残存
func (c *Cluster) DeleteNode(id string) error {
	if err := c.st.remove(id); err != nil {
		return err
	}
	c.mu.Lock()
	n := c.nodes[id]
	delete(c.nodes, id)
	for _, index := range []map[string]indexEntry{c.vms, c.snaps} {
		for k, e := range index {
			if e.node == id {
				delete(index, k)
			}
		}
	}
	c.mu.Unlock()
	if err := c.egress.prune(id, nil); err != nil {
		c.log.Error("prune egress policies", "node", id, "err", err)
	}
	if n != nil {
		for _, t := range n.tunnels {
			t.close()
		}
	}
	return nil
}
