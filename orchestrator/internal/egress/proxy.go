package egress

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// ゲストの80, 443, 53番宛てのDNAT先
const (
	HTTPPort  = 15080
	HTTPSPort = 15443
	DNSPort   = 15053
)

const (
	helloTimeout   = 10 * time.Second
	dialTimeout    = 10 * time.Second
	dnsTimeout     = 5 * time.Second
	minAllowTTL    = time.Hour
	maxDNSMessage  = 65535
	IP_FREEBIND    = 15
	blockedMessage = "blocked by egress policy\n"
)

// ホストLAN, メタデータサーバ, マルチキャスト等
var BlockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

func blockedAddr(a netip.Addr) bool {
	a = a.Unmap()
	if a.Is6() {
		return !a.IsGlobalUnicast() || a.IsPrivate()
	}
	for _, p := range BlockedPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

type VMNetwork struct {
	// ホスト側vethアドレス, 待ち受け先
	HostAddr netip.Addr `json:"host_addr"`
	// 名前空間側vethアドレス, 接続元
	PeerAddr netip.Addr `json:"peer_addr"`
	Netns    string     `json:"netns"`
	LogFile  string     `json:"log_file"`
}

type Proxy struct {
	log *slog.Logger
	// テスト時の差替え用
	dial        func(ctx context.Context, network, addr string) (net.Conn, error)
	dnsUpstream string
	nft         func(netns, script string) error
	origDst     func(netns string, remote netip.AddrPort) (netip.Addr, error)
	transport   *http.Transport

	issuer atomic.Pointer[issuer]

	mu  sync.Mutex
	vms map[string]*vmProxy
}

func NewProxy(log *slog.Logger, dnsUpstream string) *Proxy {
	p := &Proxy{log: log, dnsUpstream: dnsUpstream, vms: map[string]*vmProxy{}, nft: nftInNetns, origDst: originalDst}
	d := &net.Dialer{Timeout: dialTimeout, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || blockedAddr(ap.Addr()) {
			return fmt.Errorf("destination %s is not allowed", address)
		}
		return nil
	}}
	p.dial = d.DialContext
	p.transport = &http.Transport{
		DialContext:           func(ctx context.Context, network, addr string) (net.Conn, error) { return p.dial(ctx, network, addr) },
		ForceAttemptHTTP2:     true,
		TLSClientConfig:       &tls.Config{},
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   dialTimeout,
		ExpectContinueTimeout: time.Second,
	}
	return p
}

func (p *Proxy) SetCA(certPEM, keyPEM []byte) error {
	s, err := newIssuer(certPEM, keyPEM)
	if err != nil {
		return err
	}
	p.issuer.Store(s)
	return nil
}

type vmProxy struct {
	p   *Proxy
	id  string
	net VMNetwork
	log *auditLog

	policy atomic.Pointer[Policy]

	closers []io.Closer
	mitm    *http.Server
	mitmLn  *chanListener
	sni     sync.Map
}

type VMState struct {
	ID        string    `json:"id"`
	Network   VMNetwork `json:"network"`
	HasPolicy bool      `json:"has_policy"`
}

func (p *Proxy) VMs() []VMState {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]VMState, 0, len(p.vms))
	for _, v := range p.vms {
		out = append(out, VMState{ID: v.id, Network: v.net, HasPolicy: v.policy.Load() != nil})
	}
	return out
}

// アドレス不変時は既存の待ち受けとポリシを維持
func (p *Proxy) SetNetwork(id string, n VMNetwork) error {
	if !n.HostAddr.Is4() || !n.PeerAddr.Is4() {
		return errors.New("host_addr and peer_addr must be IPv4 addresses")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var keep *Policy
	if old, ok := p.vms[id]; ok {
		if old.net == n {
			return nil
		}
		keep = old.policy.Load()
		old.close()
	}
	v := &vmProxy{p: p, id: id, net: n, log: newAuditLog(n.LogFile)}
	if keep != nil {
		v.policy.Store(keep)
	}
	if err := v.listen(); err != nil {
		v.close()
		delete(p.vms, id)
		return err
	}
	if n.Netns != "" {
		ctx, cancel := context.WithCancel(context.Background())
		go v.watchNFLog(ctx)
		v.closers = append(v.closers, closerFunc(cancel))
	}
	p.vms[id] = v
	return nil
}

// nilで全通信拒否
func (p *Proxy) SetPolicy(id string, pol *Policy) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.vms[id]
	if !ok {
		return fmt.Errorf("vm %s is not registered", id)
	}
	v.policy.Store(pol)
	// 旧ポリシの許可を破棄, 確立済み接続は維持
	if v.net.Netns != "" {
		if err := p.nft(v.net.Netns, resetScript(pol)); err != nil {
			p.log.Error("reset egress allow sets", "vm", id, "err", err)
		}
	}
	return nil
}

func (p *Proxy) Remove(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if v, ok := p.vms[id]; ok {
		v.close()
		delete(p.vms, id)
	}
}

func (p *Proxy) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, v := range p.vms {
		v.close()
		delete(p.vms, id)
	}
}

// vethの作成前でも待ち受け可能
func freebind(_, _ string, c syscall.RawConn) error {
	var serr error
	err := c.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, IP_FREEBIND, 1)
	})
	if err != nil {
		return err
	}
	return serr
}

func (v *vmProxy) listen() error {
	lc := net.ListenConfig{Control: freebind}
	ctx := context.Background()
	addr := func(port int) string { return netip.AddrPortFrom(v.net.HostAddr, uint16(port)).String() }
	httpLn, err := lc.Listen(ctx, "tcp4", addr(HTTPPort))
	if err != nil {
		return err
	}
	v.closers = append(v.closers, httpLn)
	tlsLn, err := lc.Listen(ctx, "tcp4", addr(HTTPSPort))
	if err != nil {
		return err
	}
	v.closers = append(v.closers, tlsLn)
	dnsTCP, err := lc.Listen(ctx, "tcp4", addr(DNSPort))
	if err != nil {
		return err
	}
	v.closers = append(v.closers, dnsTCP)
	dnsUDP, err := lc.ListenPacket(ctx, "udp4", addr(DNSPort))
	if err != nil {
		return err
	}
	v.closers = append(v.closers, dnsUDP)

	httpSrv := &http.Server{Handler: http.HandlerFunc(v.serveHTTP), ReadHeaderTimeout: helloTimeout}
	v.closers = append(v.closers, httpSrv)
	go httpSrv.Serve(&peerListener{Listener: httpLn, peer: v.net.PeerAddr})

	v.mitmLn = newChanListener(tlsLn.Addr())
	v.mitm = &http.Server{
		Handler:           http.HandlerFunc(v.serveInspect),
		ReadHeaderTimeout: helloTimeout,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if host, ok := v.sni.Load(c); ok {
				return context.WithValue(ctx, sniKey{}, host)
			}
			return ctx
		},
		ConnState: func(c net.Conn, s http.ConnState) {
			if s == http.StateClosed || s == http.StateHijacked {
				v.sni.Delete(c)
			}
		},
	}
	v.mitm.Protocols = new(http.Protocols)
	v.mitm.Protocols.SetHTTP1(true)
	v.mitm.Protocols.SetHTTP2(true)
	v.closers = append(v.closers, v.mitm)
	go v.mitm.Serve(v.mitmLn)

	go v.acceptLoop(tlsLn, v.handleTLS)
	go v.acceptLoop(dnsTCP, v.handleDNSTCP)
	go v.serveDNSUDP(dnsUDP)
	return nil
}

func (v *vmProxy) close() {
	for i := len(v.closers) - 1; i >= 0; i-- {
		v.closers[i].Close()
	}
	v.closers = nil
	v.log.close()
}

func (v *vmProxy) fromPeer(addr net.Addr) bool {
	ap, err := netip.ParseAddrPort(addr.String())
	return err == nil && ap.Addr().Unmap() == v.net.PeerAddr
}

func (v *vmProxy) acceptLoop(ln net.Listener, handle func(net.Conn)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if !v.fromPeer(c.RemoteAddr()) {
			c.Close()
			continue
		}
		go handle(c)
	}
}

func (v *vmProxy) deny(e LogEntry, reason string) {
	e.Decision, e.Reason = "deny", reason
	v.log.write(e)
}

type sniKey struct{}

// 読み取った内容は呼び出し側で再送
func peekClientHello(c net.Conn) (*tls.ClientHelloInfo, []byte, error) {
	var buf bytes.Buffer
	var hello *tls.ClientHelloInfo
	err := tls.Server(readOnlyConn{r: io.TeeReader(c, &buf)}, &tls.Config{
		GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			hello = h
			return nil, errStopHandshake
		},
	}).Handshake()
	if hello == nil {
		return nil, nil, err
	}
	return hello, buf.Bytes(), nil
}

var errStopHandshake = errors.New("stop after client hello")

type readOnlyConn struct {
	net.Conn
	r io.Reader
}

func (c readOnlyConn) Read(p []byte) (int, error)     { return c.r.Read(p) }
func (readOnlyConn) Write([]byte) (int, error)        { return 0, io.ErrClosedPipe }
func (readOnlyConn) Close() error                     { return nil }
func (readOnlyConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (readOnlyConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (readOnlyConn) SetDeadline(time.Time) error      { return nil }
func (readOnlyConn) SetReadDeadline(time.Time) error  { return nil }
func (readOnlyConn) SetWriteDeadline(time.Time) error { return nil }

type prefixConn struct {
	net.Conn
	r io.Reader
}

func (c *prefixConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (v *vmProxy) handleTLS(c net.Conn) {
	c.SetReadDeadline(time.Now().Add(helloTimeout))
	hello, prefix, err := peekClientHello(c)
	if err != nil {
		c.Close()
		return
	}
	c.SetReadDeadline(time.Time{})
	host := NormalizeHost(hello.ServerName)
	// IPアドレス宛てはSNIなし
	if remote, err := netip.ParseAddrPort(c.RemoteAddr().String()); host == "" && err == nil {
		if a, err := v.p.origDst(v.net.Netns, remote); err == nil {
			host = a.String()
		}
	}
	e := LogEntry{Protocol: "tls", Host: host}
	pol := v.policy.Load()
	switch {
	case pol == nil:
		v.deny(e, "no policy")
		c.Close()
		return
	case host == "":
		v.deny(e, "no server name")
		c.Close()
		return
	}
	switch pol.TLSMode(host) {
	case ModeSplice:
		v.splice(c, prefix, host, e)
	case ModeInspect:
		v.inspect(c, prefix, host)
	default:
		v.deny(e, "host not allowed")
		c.Close()
	}
}

func (v *vmProxy) splice(c net.Conn, prefix []byte, host string, e LogEntry) {
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	up, err := v.p.dial(ctx, "tcp", net.JoinHostPort(host, "443"))
	cancel()
	if err != nil {
		v.deny(e, err.Error())
		return
	}
	defer up.Close()
	e.Decision = "allow"
	v.log.write(e)
	if _, err := up.Write(prefix); err != nil {
		return
	}
	pipe(c, up)
}

// 片側終了時は書込み側のみ切断
func pipe(a, b net.Conn) {
	done := make(chan struct{})
	go func() {
		io.Copy(b, a)
		closeWrite(b)
		close(done)
	}()
	io.Copy(a, b)
	closeWrite(a)
	<-done
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		cw.CloseWrite()
		return
	}
	c.Close()
}

func (v *vmProxy) inspect(c net.Conn, prefix []byte, host string) {
	iss := v.p.issuer.Load()
	if iss == nil {
		v.deny(LogEntry{Protocol: "tls", Host: host}, "no egress CA certificate")
		c.Close()
		return
	}
	tc := tls.Server(&prefixConn{Conn: c, r: io.MultiReader(bytes.NewReader(prefix), c)}, &tls.Config{
		NextProtos: []string{"h2", "http/1.1"},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return iss.certificate(host, time.Now())
		},
	})
	c.SetDeadline(time.Now().Add(helloTimeout))
	if err := tc.Handshake(); err != nil {
		v.deny(LogEntry{Protocol: "tls", Host: host}, "client handshake: "+err.Error())
		tc.Close()
		return
	}
	c.SetDeadline(time.Time{})
	v.sni.Store(tc, host)
	if !v.mitmLn.push(tc) {
		v.sni.Delete(tc)
		tc.Close()
	}
}

func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return NormalizeHost(h)
	}
	return NormalizeHost(strings.Trim(hostport, "[]"))
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (v *vmProxy) serveInspect(w http.ResponseWriter, r *http.Request) {
	sni, _ := r.Context().Value(sniKey{}).(string)
	v.serve(w, r, "https", sni)
}

func (v *vmProxy) serveHTTP(w http.ResponseWriter, r *http.Request) {
	v.serve(w, r, "http", "")
}

func (v *vmProxy) serve(w http.ResponseWriter, r *http.Request, scheme, sni string) {
	host := hostOnly(r.Host)
	e := LogEntry{Protocol: scheme, Host: host, Method: r.Method, Path: r.URL.Path}
	reject := func(code int, reason string) {
		v.deny(e, reason)
		http.Error(w, blockedMessage, code)
	}
	pol := v.policy.Load()
	switch {
	case pol == nil:
		reject(http.StatusForbidden, "no policy")
		return
	case host == "":
		reject(http.StatusBadRequest, "no host")
		return
	case scheme == "https" && host != sni:
		reject(http.StatusMisdirectedRequest, "host header differs from server name "+sni)
		return
	case !CleanRequestPath(r.URL.EscapedPath(), r.URL.Path):
		reject(http.StatusForbidden, "path is not canonical")
		return
	}
	rule, ok := pol.Match(Request{
		Host:    host,
		Method:  r.Method,
		Path:    r.URL.Path,
		Secure:  scheme == "https",
		GraphQL: func() ([]Operation, error) { return GraphQLOperations(r) },
	})
	if !ok {
		reject(http.StatusForbidden, "no matching rule")
		return
	}
	if rule.Credential != "" {
		cred, _ := pol.Credential(rule.Credential)
		r.Header.Set(cred.Header, cred.Value)
		e.Credential = rule.Credential
	}
	port := "80"
	if scheme == "https" {
		port = "443"
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = scheme
			pr.Out.URL.Host = net.JoinHostPort(host, port)
			pr.Out.Host = pr.In.Host
		},
		Transport:     v.p.transport,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			e.Reason = err.Error()
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	sw := &statusWriter{ResponseWriter: w}
	rp.ServeHTTP(sw, r)
	e.Decision = "allow"
	e.Status = sw.code
	v.log.write(e)
}

func (v *vmProxy) serveDNSUDP(pc net.PacketConn) {
	buf := make([]byte, maxDNSMessage)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if !v.fromPeer(addr) {
			continue
		}
		msg := bytes.Clone(buf[:n])
		go func() {
			if resp := v.resolve(msg, "udp"); resp != nil {
				pc.WriteTo(resp, addr)
			}
		}()
	}
}

// 1接続で複数の問い合わせ
func (v *vmProxy) handleDNSTCP(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	for {
		c.SetReadDeadline(time.Now().Add(30 * time.Second))
		var hdr [2]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return
		}
		msg := make([]byte, int(hdr[0])<<8|int(hdr[1]))
		if _, err := io.ReadFull(br, msg); err != nil {
			return
		}
		resp := v.resolve(msg, "tcp")
		if resp == nil {
			return
		}
		out := append([]byte{byte(len(resp) >> 8), byte(len(resp))}, resp...)
		if _, err := c.Write(out); err != nil {
			return
		}
	}
}

func (v *vmProxy) resolve(msg []byte, network string) []byte {
	q, name, err := parseDNSQuery(msg)
	if err != nil {
		return nil
	}
	e := LogEntry{Protocol: "dns", Host: name, Method: q.Questions[0].Type.String()}
	pol := v.policy.Load()
	if pol == nil || !pol.AllowsName(name) {
		reason := "host not allowed"
		if pol == nil {
			reason = "no policy"
		}
		v.deny(e, reason)
		resp, _ := dnsErrorResponse(q, dnsmessage.RCodeNameError)
		return resp
	}
	resp, err := v.p.forwardDNS(msg, network)
	if err != nil {
		v.deny(e, "upstream: "+err.Error())
		out, _ := dnsErrorResponse(q, dnsmessage.RCodeServerFailure)
		return out
	}
	if grants := pol.Grants(name); len(grants) > 0 {
		addrs, _ := parseDNSAddrs(resp)
		addrs = filterPublic(addrs)
		if len(addrs) > 0 {
			if err := v.p.allow(v.net.Netns, addrs, grants); err != nil {
				v.p.log.Error("allow destinations", "vm", v.id, "err", err)
			}
		}
	}
	e.Decision = "allow"
	v.log.write(e)
	return resp
}

func filterPublic(addrs []dnsAddr) []dnsAddr {
	out := addrs[:0]
	for _, a := range addrs {
		if !blockedAddr(a.Addr) {
			out = append(out, a)
		}
	}
	return out
}

func (p *Proxy) forwardDNS(msg []byte, network string) ([]byte, error) {
	c, err := net.DialTimeout(network, p.dnsUpstream, dnsTimeout)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(dnsTimeout))
	if network == "udp" {
		if _, err := c.Write(msg); err != nil {
			return nil, err
		}
		buf := make([]byte, maxDNSMessage)
		n, err := c.Read(buf)
		if err != nil {
			return nil, err
		}
		return buf[:n], nil
	}
	if _, err := c.Write(append([]byte{byte(len(msg) >> 8), byte(len(msg))}, msg...)); err != nil {
		return nil, err
	}
	var hdr [2]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		return nil, err
	}
	resp := make([]byte, int(hdr[0])<<8|int(hdr[1]))
	_, err = io.ReadFull(c, resp)
	return resp, err
}

// network.goのnftables定義と一致
const (
	NetnsTable   = "sandbox"
	L4AllowSet   = "l4_allow"
	ICMPAllowSet = "icmp_allow"
	// *, IPv4アドレス, CIDRの規則
	StaticChain = "static"
	// 監査ログ記録後に許可
	AllowedChain = "allowed"
)

// 区間セットは重複不可のため結合
func grantElements(addr netip.Addr, grants []Grant, timeout string) (l4, icmp []string) {
	ranges := map[string][]PortRange{}
	for _, g := range grants {
		ranges[g.Protocol] = append(ranges[g.Protocol], g.Ports...)
	}
	for _, proto := range []string{ProtoTCP, ProtoUDP} {
		for _, pr := range mergeRanges(ranges[proto]) {
			l4 = append(l4, fmt.Sprintf("%s . %s . %s%s", addr, proto, pr, timeout))
		}
	}
	for _, pr := range mergeRanges(ranges[ProtoICMP]) {
		icmp = append(icmp, fmt.Sprintf("%s . %s%s", addr, pr, timeout))
	}
	return l4, icmp
}

func mergeRanges(in []PortRange) []PortRange {
	rs := slices.Clone(in)
	slices.SortFunc(rs, func(a, b PortRange) int { return a.Lo - b.Lo })
	var out []PortRange
	for _, r := range rs {
		if n := len(out); n > 0 && r.Lo <= out[n-1].Hi+1 {
			out[n-1].Hi = max(out[n-1].Hi, r.Hi)
			continue
		}
		out = append(out, r)
	}
	return out
}

func elementScript(l4, icmp []string) string {
	var b strings.Builder
	if len(l4) > 0 {
		fmt.Fprintf(&b, "add element ip %s %s { %s }\n", NetnsTable, L4AllowSet, strings.Join(l4, ", "))
	}
	if len(icmp) > 0 {
		fmt.Fprintf(&b, "add element ip %s %s { %s }\n", NetnsTable, ICMPAllowSet, strings.Join(icmp, ", "))
	}
	return b.String()
}

// セットを空にし静的な宛先をチェインへ登録, セットは包含する区間を追加不可
func resetScript(pol *Policy) string {
	var b strings.Builder
	fmt.Fprintf(&b, "flush set ip %[1]s %[2]s\nflush set ip %[1]s %[3]s\nflush chain ip %[1]s %[4]s\n", NetnsTable, L4AllowSet, ICMPAllowSet, StaticChain)
	if pol == nil {
		return b.String()
	}
	for _, g := range pol.StaticGrants() {
		var vals []string
		for _, pr := range mergeRanges(g.Ports) {
			vals = append(vals, pr.String())
		}
		match := fmt.Sprintf("meta l4proto %s th dport", g.Protocol)
		if g.Protocol == ProtoICMP {
			match = "icmp type"
		}
		fmt.Fprintf(&b, "add rule ip %s %s ip daddr %s %s { %s } goto %s\n", NetnsTable, StaticChain, g.Prefix, match, strings.Join(vals, ", "), AllowedChain)
	}
	return b.String()
}

// 既存要素は削除後に追加し期限更新
func (p *Proxy) allow(netns string, addrs []dnsAddr, grants []Grant) error {
	var l4, icmp []string
	for _, a := range addrs {
		ttl := max(a.TTL, minAllowTTL)
		x, y := grantElements(a.Addr, grants, fmt.Sprintf(" timeout %ds", int(ttl.Seconds())))
		l4, icmp = append(l4, x...), append(icmp, y...)
	}
	add := elementScript(l4, icmp)
	var refresh strings.Builder
	for _, set := range []struct {
		name string
		els  []string
	}{{L4AllowSet, l4}, {ICMPAllowSet, icmp}} {
		for _, el := range set.els {
			el, _, _ = strings.Cut(el, " timeout ")
			fmt.Fprintf(&refresh, "destroy element ip %s %s { %s }\n", NetnsTable, set.name, el)
		}
	}
	err := p.nft(netns, refresh.String()+add)
	if err != nil {
		err = p.nft(netns, add)
	}
	return err
}

func nftInNetns(netns, script string) error {
	cmd := exec.Command("ip", "netns", "exec", netns, "nft", "-f", "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("nft in %s: %w: %s", netns, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// 接続元の検証済み接続のみ返す
type peerListener struct {
	net.Listener
	peer netip.Addr
}

func (l *peerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		ap, perr := netip.ParseAddrPort(c.RemoteAddr().String())
		if perr == nil && ap.Addr().Unmap() == l.peer {
			return c, nil
		}
		c.Close()
	}
}

// 復号済みTLS接続の受け渡し
type chanListener struct {
	addr net.Addr
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{addr: addr, ch: make(chan net.Conn), done: make(chan struct{})}
}

func (l *chanListener) push(c net.Conn) bool {
	select {
	case l.ch <- c:
		return true
	case <-l.done:
		return false
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }
