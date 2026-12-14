package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/chan-mai/sandbox/gateway/internal/account"
	"github.com/chan-mai/sandbox/gateway/internal/api"
	"github.com/chan-mai/sandbox/gateway/internal/cluster"
	"github.com/chan-mai/sandbox/gateway/internal/metrics"
	"github.com/chan-mai/sandbox/gateway/internal/pki"
	"github.com/chan-mai/sandbox/gateway/internal/schema"
)

// リリース時に-ldflags -Xで設定
var version = "dev"

const defaultAdminSocket = "/run/sandbox-gateway/admin.sock"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	for name, cmd := range map[string]func([]string) error{"enroll": runEnroll, "invite": runInvite, "add-node": runAddNode} {
		if rest, ok := subcommand(os.Args[1:], name); ok {
			if err := cmd(rest); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				os.Exit(1)
			}
			return
		}
	}

	stateDir := flag.String("state-dir", "/var/lib/sandbox-gateway", "directory for accounts, nodes and the internal CA")
	listen := flag.String("listen", "127.0.0.1:7070", "HTTP API listen address")
	tunnelListen := flag.String("tunnel-listen", ":7443", "listen address for orchestrator tunnels (mTLS)")
	tunnelAdvertise := flag.String("tunnel-advertise", "", "host:port orchestrators connect to, shown in join commands; defaults to the web UI host and the -tunnel-listen port")
	adminSocket := flag.String("admin-socket", defaultAdminSocket, "unix socket for host-local admin commands 'gateway invite', 'gateway enroll' and 'gateway add-node', empty disables")
	metricsListen := flag.String("metrics-listen", "", "listen address for Prometheus metrics at /metrics, empty disables")
	previewDomain := flag.String("preview-domain", "localhost", "domain for port previews served at p<port>-<vm-id>.<domain>, empty disables")
	publicURL := flag.String("public-url", "", "origin such as https://sandbox.example.com used in desktop and port preview URLs; defaults to the scheme and host of each request")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}
	cfg := config{stateDir: *stateDir, listen: *listen, tunnelListen: *tunnelListen, tunnelAdvertise: *tunnelAdvertise, adminSocket: *adminSocket, metricsListen: *metricsListen, previewDomain: *previewDomain, publicURL: *publicURL}
	if err := run(log, cfg); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// 先頭のフラグを除外して判定
func subcommand(args []string, name string) ([]string, bool) {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			return args[i+1:], a == name
		}
	}
	return nil, false
}

type config struct {
	stateDir        string
	listen          string
	tunnelListen    string
	tunnelAdvertise string
	adminSocket     string
	metricsListen   string
	previewDomain   string
	publicURL       string
}

func advertiseAddr(cfg config, origin string) (string, error) {
	if cfg.tunnelAdvertise != "" {
		return cfg.tunnelAdvertise, nil
	}
	_, port, err := net.SplitHostPort(cfg.tunnelListen)
	if err != nil {
		return "", fmt.Errorf("invalid -tunnel-listen: %w", err)
	}
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("cannot derive -tunnel-advertise from %q", origin)
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}

func run(log *slog.Logger, cfg config) error {
	origin := os.Getenv("SANDBOX_WEBAUTHN_ORIGIN")
	if origin == "" {
		return errors.New("SANDBOX_WEBAUTHN_ORIGIN is required, set it to the web UI origin such as https://sandbox.example.com")
	}
	advertise, err := advertiseAddr(cfg, origin)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("starting", "version", version)
	if err := os.MkdirAll(cfg.stateDir, 0o700); err != nil {
		return err
	}
	// 状態読込前に二重起動を検出
	var adminLn net.Listener
	if cfg.adminSocket != "" {
		if adminLn, err = listenAdminSocket(cfg.adminSocket); err != nil {
			return err
		}
		defer adminLn.Close()
	}
	if err := schema.Ensure(cfg.stateDir, nil); err != nil {
		return err
	}
	ca, err := pki.LoadCA(cfg.stateDir)
	if err != nil {
		return err
	}
	egressCA, err := pki.LoadEgressCA(cfg.stateDir)
	if err != nil {
		return err
	}
	c, err := cluster.Open(cluster.Options{
		CA:           ca,
		EgressCA:     egressCA,
		StorePath:    filepath.Join(cfg.stateDir, "nodes.json"),
		EgressPath:   filepath.Join(cfg.stateDir, "egress.json"),
		PoliciesPath: filepath.Join(cfg.stateDir, "egress-policies.json"),
		Advertise:    advertise,
		Version:      version,
	}, log)
	if err != nil {
		return err
	}
	auth, err := api.LoadAuth(filepath.Join(cfg.stateDir, "access-key"))
	if err != nil {
		return err
	}
	accounts, err := account.Open(filepath.Join(cfg.stateDir, "accounts.json"), log)
	if err != nil {
		return err
	}
	s, err := api.New(c, auth, accounts, log, api.Options{WebAuthnOrigin: origin, PreviewDomain: cfg.previewDomain, PublicURL: cfg.publicURL})
	if err != nil {
		return err
	}
	tunnelLn, err := net.Listen("tcp", cfg.tunnelListen)
	if err != nil {
		return err
	}

	m := metrics.New(c)
	srv := &http.Server{
		Addr:              cfg.listen,
		Handler:           m.Instrument(s.Handler()),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 4)
	go func() {
		log.Info("listening", "addr", cfg.listen, "state_dir", cfg.stateDir)
		errc <- srv.ListenAndServe()
	}()
	go func() {
		log.Info("tunnel listening", "addr", cfg.tunnelListen, "advertise", advertise, "ca_hash", ca.Hash())
		errc <- c.ServeTunnels(ctx, tunnelLn)
	}()
	go c.Run(ctx)
	var adminSrv *http.Server
	if adminLn != nil {
		adminSrv = &http.Server{Handler: s.AdminSocketHandler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			log.Info("admin socket listening", "path", cfg.adminSocket)
			errc <- adminSrv.Serve(adminLn)
		}()
	}
	var metricsSrv *http.Server
	if cfg.metricsListen != "" {
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", m.Handler())
		metricsSrv = &http.Server{Addr: cfg.metricsListen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		go func() {
			log.Info("metrics listening", "addr", cfg.metricsListen)
			errc <- metricsSrv.ListenAndServe()
		}()
	}
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if adminSrv != nil {
		adminSrv.Shutdown(shutdownCtx)
	}
	if metricsSrv != nil {
		metricsSrv.Shutdown(shutdownCtx)
	}
	return srv.Shutdown(shutdownCtx)
}

// root以外の接続不可
func listenAdminSocket(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if c, err := net.Dial("unix", path); err == nil {
		c.Close()
		return nil, fmt.Errorf("admin socket %s is in use by another gateway", path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	old := syscall.Umask(0o077)
	ln, err := net.Listen("unix", path)
	syscall.Umask(old)
	return ln, err
}

func runEnroll(args []string) error {
	fs := flag.NewFlagSet("enroll", flag.ExitOnError)
	socket := fs.String("admin-socket", defaultAdminSocket, "unix socket of the running gateway")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: gateway enroll [-admin-socket path] <user>")
		fmt.Fprintln(fs.Output(), "prints a one-time link to add a passkey to an existing user")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	var out struct {
		URL       string    `json:"url"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := adminRequest(*socket, "/enrollments/"+url.PathEscape(fs.Arg(0)), nil, &out); err != nil {
		return err
	}
	fmt.Println(out.URL)
	fmt.Fprintf(os.Stderr, "expires at %s\n", out.ExpiresAt.Local().Format(time.RFC3339))
	return nil
}

func runInvite(args []string) error {
	fs := flag.NewFlagSet("invite", flag.ExitOnError)
	socket := fs.String("admin-socket", defaultAdminSocket, "unix socket of the running gateway")
	role := fs.String("role", "user", "role of the invited user: admin or user")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: gateway invite [-admin-socket path] [-role admin|user]")
		fmt.Fprintln(fs.Output(), "prints a one-time link to register a new user with a name and a passkey")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() != 0 {
		fs.Usage()
		os.Exit(2)
	}
	if _, err := account.ParseRole(*role); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"role": *role})
	var out struct {
		URL       string    `json:"url"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := adminRequest(*socket, "/invitations", body, &out); err != nil {
		return err
	}
	fmt.Println(out.URL)
	fmt.Fprintf(os.Stderr, "expires at %s\n", out.ExpiresAt.Local().Format(time.RFC3339))
	return nil
}

func runAddNode(args []string) error {
	fs := flag.NewFlagSet("add-node", flag.ExitOnError)
	socket := fs.String("admin-socket", defaultAdminSocket, "unix socket of the running gateway")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: gateway add-node [-admin-socket path] <name>")
		fmt.Fprintln(fs.Output(), "registers an orchestrator node and prints the command to run on its host")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	body, _ := json.Marshal(map[string]string{"name": fs.Arg(0)})
	var out cluster.AddedNode
	if err := adminRequest(*socket, "/nodes", body, &out); err != nil {
		return err
	}
	fmt.Println(out.Join.Command)
	fmt.Fprintf(os.Stderr, "join token expires at %s\n", out.Join.ExpiresAt.Local().Format(time.RFC3339))
	return nil
}

func adminRequest(socket, path string, body []byte, out any) error {
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
	}
	if body == nil {
		body = []byte("{}")
	}
	res, err := client.Post("http://admin"+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		var e struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(res.Body).Decode(&e) != nil || e.Error == "" {
			return fmt.Errorf("gateway returned HTTP %d", res.StatusCode)
		}
		return errors.New(e.Error)
	}
	return json.NewDecoder(res.Body).Decode(out)
}
