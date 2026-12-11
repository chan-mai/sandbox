package egress

import (
	"bufio"
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/chan-mai/sandbox/orchestrator/internal/logfile"
)

// orchestrator自身を再実行するサブコマンド
const ProxyCommand = "egress-proxy"

const (
	controlSocket  = "control.sock"
	proxyLog       = "proxy.log"
	keyFile        = "ca-key.pem"
	certFile       = "ca.pem"
	rootFile       = "root.pem"
	monitorEvery   = 2 * time.Second
	proxyStartWait = 10 * time.Second
)

type status struct {
	PID     int    `json:"pid"`
	Version string `json:"version"`
	BootID  string `json:"boot_id"`
}

type caBody struct {
	Cert string `json:"cert"`
	Key  string `json:"key,omitempty"`
	Root string `json:"root,omitempty"`
}

// プロキシのプロセス内で動作
func RunProxy(ctx context.Context, log *slog.Logger, sock, dnsUpstream, version string) error {
	if dnsUpstream == "" {
		dnsUpstream = systemResolver()
	}
	p := NewProxy(log, dnsUpstream)
	defer p.Close()
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		return err
	}
	if c, err := net.Dial("unix", sock); err == nil {
		c.Close()
		return fmt.Errorf("control socket %s is in use", sock)
	}
	os.Remove(sock)
	old := syscall.Umask(0o077)
	ln, err := net.Listen("unix", sock)
	syscall.Umask(old)
	if err != nil {
		return err
	}
	b := make([]byte, 8)
	rand.Read(b)
	st := status{PID: os.Getpid(), Version: version, BootID: hex.EncodeToString(b)}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	srv := &http.Server{Handler: controlHandler(p, st, cancel), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	log.Info("egress proxy started", "control", sock, "dns_upstream", dnsUpstream, "version", version)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// resolv.confの先頭, 未設定時は1.1.1.1
func systemResolver() string {
	f, err := os.Open("/etc/resolv.conf")
	if err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) >= 2 && fields[0] == "nameserver" {
				if a, err := netip.ParseAddr(fields[1]); err == nil {
					return netip.AddrPortFrom(a, 53).String()
				}
			}
		}
	}
	return "1.1.1.1:53"
}

func controlHandler(p *Proxy, st status, stop func()) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /v1/shutdown", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
		go stop()
	})
	mux.HandleFunc("PUT /v1/ca", func(w http.ResponseWriter, r *http.Request) {
		var req caBody
		if !decode(w, r, &req) {
			return
		}
		respondErr(w, p.SetCA([]byte(req.Cert), []byte(req.Key)))
	})
	mux.HandleFunc("GET /v1/vms", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, p.VMs())
	})
	mux.HandleFunc("PUT /v1/vms/{id}/network", func(w http.ResponseWriter, r *http.Request) {
		var req VMNetwork
		if !decode(w, r, &req) {
			return
		}
		respondErr(w, p.SetNetwork(r.PathValue("id"), req))
	})
	mux.HandleFunc("PUT /v1/vms/{id}/policy", func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
		if err != nil {
			respondErr(w, err)
			return
		}
		var pol *Policy
		if t := bytes.TrimSpace(data); len(t) > 0 && !bytes.Equal(t, []byte("null")) {
			if pol, err = ParsePolicy(t); err != nil {
				respondErr(w, err)
				return
			}
		}
		respondErr(w, p.SetPolicy(r.PathValue("id"), pol))
	})
	mux.HandleFunc("DELETE /v1/vms/{id}", func(w http.ResponseWriter, r *http.Request) {
		p.Remove(r.PathValue("id"))
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return false
	}
	return true
}

func respondErr(w http.ResponseWriter, err error) {
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// orchestrator側, ポリシとクレデンシャルはメモリ上のみ
type Controller struct {
	exe     string
	dir     string
	version string
	log     *slog.Logger
	client  *http.Client
	key     crypto.Signer
	keyPEM  []byte

	mu       sync.Mutex
	nets     map[string]VMNetwork
	policies map[string]*Policy
	// 登録解除の送信失敗分, 監視周期で再送
	unregister map[string]bool
	certPEM    []byte
	rootPEM    []byte
	bootID     string
	started    bool
	onRoot     func()
}

func NewController(exe, dir, version string, log *slog.Logger) (*Controller, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	key, keyPEM, err := loadOrCreateKey(filepath.Join(dir, keyFile))
	if err != nil {
		return nil, err
	}
	c := &Controller{exe: exe, dir: dir, version: version, log: log, key: key, keyPEM: keyPEM, nets: map[string]VMNetwork{}, policies: map[string]*Policy{}, unregister: map[string]bool{}}
	sock := filepath.Join(dir, controlSocket)
	c.client = &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		}},
	}
	certPEM, cerr := os.ReadFile(filepath.Join(dir, certFile))
	rootPEM, rerr := os.ReadFile(filepath.Join(dir, rootFile))
	if cerr == nil && rerr == nil && checkIntermediate(certPEM, rootPEM, key, time.Now()) == nil {
		c.certPEM, c.rootPEM = certPEM, rootPEM
	}
	return c, nil
}

// ベーススナップショットの再作成用
func (c *Controller) OnRootChange(fn func()) {
	c.mu.Lock()
	c.onRoot = fn
	c.mu.Unlock()
}

func (c *Controller) RootPEM() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rootPEM
}

func (c *Controller) RootFingerprint() string {
	root, err := parseCertPEM(c.RootPEM())
	if err != nil {
		return ""
	}
	return Fingerprint(root)
}

func (c *Controller) CSR() ([]byte, error) {
	return createCSR(c.key, "sandbox egress node")
}

func (c *Controller) SetCA(certPEM, rootPEM []byte) error {
	if err := checkIntermediate(certPEM, rootPEM, c.key, time.Now()); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := writeAtomic(filepath.Join(c.dir, rootFile), rootPEM, 0o644); err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(c.dir, certFile), certPEM, 0o644); err != nil {
		return err
	}
	c.mu.Lock()
	changed := !bytes.Equal(c.rootPEM, rootPEM)
	c.certPEM, c.rootPEM = certPEM, rootPEM
	onRoot := c.onRoot
	c.mu.Unlock()
	if err := c.pushCA(); err != nil {
		c.log.Warn("send egress ca to proxy", "err", err)
	}
	if changed && onRoot != nil {
		onRoot()
	}
	return nil
}

func (c *Controller) RegisterVM(id string, n VMNetwork) {
	c.mu.Lock()
	c.nets[id] = n
	delete(c.unregister, id)
	pol := c.policies[id]
	started := c.started
	c.mu.Unlock()
	if !started {
		return
	}
	if err := c.put("/v1/vms/"+id+"/network", n); err != nil {
		c.log.Warn("register vm to egress proxy", "vm", id, "err", err)
		return
	}
	if pol != nil {
		if err := c.put("/v1/vms/"+id+"/policy", pol); err != nil {
			c.log.Warn("send egress policy", "vm", id, "err", err)
		}
	}
}

func (c *Controller) UnregisterVM(id string) {
	c.mu.Lock()
	delete(c.nets, id)
	delete(c.policies, id)
	started := c.started
	c.mu.Unlock()
	if started {
		if err := c.do(http.MethodDelete, "/v1/vms/"+id, nil); err != nil {
			c.log.Warn("unregister vm from egress proxy", "vm", id, "err", err)
			c.mu.Lock()
			if _, ok := c.nets[id]; !ok {
				c.unregister[id] = true
			}
			c.mu.Unlock()
		}
	}
}

func (c *Controller) retryUnregister() {
	c.mu.Lock()
	ids := slices.Collect(maps.Keys(c.unregister))
	c.mu.Unlock()
	for _, id := range ids {
		c.mu.Lock()
		_, registered := c.nets[id]
		if registered {
			delete(c.unregister, id)
		}
		c.mu.Unlock()
		if registered {
			continue
		}
		if err := c.do(http.MethodDelete, "/v1/vms/"+id, nil); err != nil {
			c.log.Warn("unregister vm from egress proxy", "vm", id, "err", err)
			continue
		}
		c.mu.Lock()
		delete(c.unregister, id)
		c.mu.Unlock()
	}
}

// nilで全通信拒否, 未登録VMは登録時に送信
func (c *Controller) SetPolicy(id string, pol *Policy) error {
	c.mu.Lock()
	if pol == nil {
		delete(c.policies, id)
	} else {
		c.policies[id] = pol
	}
	_, registered := c.nets[id]
	started := c.started
	c.mu.Unlock()
	if !registered || !started {
		return nil
	}
	return c.put("/v1/vms/"+id+"/policy", pol)
}

// プロセス継続時は既存ポリシを維持
func (c *Controller) Start(ctx context.Context) error {
	c.mu.Lock()
	c.started = true
	c.mu.Unlock()
	if _, err := c.ensureProxy(); err != nil {
		return err
	}
	go c.monitor(ctx)
	return nil
}

func (c *Controller) monitor(ctx context.Context) {
	t := time.NewTicker(monitorEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := logfile.Rotate(filepath.Join(c.dir, proxyLog), logfile.MaxSize); err != nil {
			c.log.Warn("rotate egress proxy log", "err", err)
		}
		if _, err := c.ensureProxy(); err != nil {
			c.log.Error("egress proxy", "err", err)
			continue
		}
		c.retryUnregister()
	}
}

func (c *Controller) ensureProxy() (status, error) {
	st, err := c.status()
	if err == nil && st.Version != c.version {
		c.log.Info("replacing egress proxy", "old_version", st.Version, "version", c.version)
		c.do(http.MethodPost, "/v1/shutdown", nil)
		c.waitDown()
		err = errors.New("replaced")
	}
	if err != nil {
		if st, err = c.spawn(); err != nil {
			return status{}, err
		}
	}
	c.mu.Lock()
	changed := c.bootID != st.BootID
	c.bootID = st.BootID
	c.mu.Unlock()
	if changed {
		c.resync()
	}
	return st, nil
}

func (c *Controller) waitDown() {
	deadline := time.Now().Add(proxyStartWait)
	for time.Now().Before(deadline) {
		if _, err := c.status(); err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (c *Controller) spawn() (status, error) {
	logf, err := os.OpenFile(filepath.Join(c.dir, proxyLog), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return status{}, err
	}
	defer logf.Close()
	cmd := exec.Command(c.exe, ProxyCommand, "-control", filepath.Join(c.dir, controlSocket), "-version", c.version)
	cmd.Stdout = logf
	cmd.Stderr = logf
	// orchestrator再起動中の通信継続
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return status{}, fmt.Errorf("start egress proxy: %w", err)
	}
	go cmd.Wait()
	deadline := time.Now().Add(proxyStartWait)
	for {
		st, err := c.status()
		if err == nil {
			c.log.Info("egress proxy started", "pid", st.PID)
			return st, nil
		}
		if time.Now().After(deadline) {
			return status{}, fmt.Errorf("egress proxy did not start, see %s: %w", filepath.Join(c.dir, proxyLog), err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (c *Controller) resync() {
	if err := c.pushCA(); err != nil {
		c.log.Warn("send egress ca to proxy", "err", err)
	}
	c.mu.Lock()
	nets := make(map[string]VMNetwork, len(c.nets))
	for k, v := range c.nets {
		nets[k] = v
	}
	c.mu.Unlock()
	for id, n := range nets {
		c.RegisterVM(id, n)
	}
	c.reconcile()
}

func (c *Controller) reconcile() {
	var vms []VMState
	if err := c.get("/v1/vms", &vms); err != nil {
		c.log.Warn("list egress proxy vms", "err", err)
		return
	}
	c.mu.Lock()
	var stale []string
	var missing []string
	for _, v := range vms {
		if _, ok := c.nets[v.ID]; !ok {
			stale = append(stale, v.ID)
		}
	}
	for id := range c.nets {
		found := false
		for _, v := range vms {
			found = found || v.ID == id
		}
		if !found {
			missing = append(missing, id)
		}
	}
	c.mu.Unlock()
	for _, id := range stale {
		c.do(http.MethodDelete, "/v1/vms/"+id, nil)
	}
	for _, id := range missing {
		c.mu.Lock()
		n := c.nets[id]
		c.mu.Unlock()
		c.RegisterVM(id, n)
	}
}

func (c *Controller) pushCA() error {
	c.mu.Lock()
	cert := c.certPEM
	c.mu.Unlock()
	if cert == nil {
		return nil
	}
	return c.put("/v1/ca", caBody{Cert: string(cert), Key: string(c.keyPEM)})
}

func (c *Controller) status() (status, error) {
	var st status
	err := c.get("/v1/status", &st)
	return st, err
}

func (c *Controller) get(path string, out any) error {
	res, err := c.client.Get("http://egress" + path)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", path, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func (c *Controller) put(path string, body any) error {
	return c.do(http.MethodPut, path, body)
}

func (c *Controller) do(method, path string, body any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, "http://egress"+path, r)
	if err != nil {
		return err
	}
	res, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&e)
		return fmt.Errorf("%s %s: %s %s", method, path, res.Status, e.Error)
	}
	return nil
}
