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

	"github.com/chan-mai/sandbox/orchestrator/internal/account"
	"github.com/chan-mai/sandbox/orchestrator/internal/api"
	"github.com/chan-mai/sandbox/orchestrator/internal/sandbox"
	"github.com/chan-mai/sandbox/orchestrator/internal/uffd"
)

// リリース時に-ldflags -Xで設定
var version = "dev"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if len(os.Args) > 1 && os.Args[1] == sandbox.JailExecCommand {
		err := sandbox.RunJailExec(os.Args[2:])
		log.Error("jail exec failed", "err", err)
		os.Exit(1)
	}
	for name, cmd := range map[string]func([]string) error{"enroll": runEnroll, "invite": runInvite} {
		if rest, ok := subcommand(os.Args[1:], name); ok {
			if err := cmd(rest); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				os.Exit(1)
			}
			return
		}
	}
	if len(os.Args) > 1 && os.Args[1] == sandbox.UffdHandlerCommand {
		if err := runUffdHandler(log, os.Args[2:]); err != nil {
			log.Error("uffd handler failed", "err", err)
			os.Exit(1)
		}
		return
	}

	image := flag.String("image", "", "guest image: a local directory (path starting with / or .) or an OCI reference such as ghcr.io/chan-mai/sandbox-image:1.0.0")
	stateDir := flag.String("state-dir", "/var/lib/sandbox", "directory for VM and snapshot data (must be on btrfs)")
	listen := flag.String("listen", "127.0.0.1:7070", "HTTP API listen address")
	adminSocket := flag.String("admin-socket", defaultAdminSocket, "unix socket for host-local admin commands 'orchestrator invite' and 'orchestrator enroll', empty disables")
	hugePages := flag.String("huge-pages", "2M", "machine-config huge_pages for new VMs: None, Transparent, 2M or empty for the value in image.json")
	base := flag.Bool("base", true, "create new VMs by restoring a base snapshot built in the background at startup")
	jailUIDBase := flag.Int("jail-uid-base", 900000, "first uid/gid assigned to jailed firecracker processes, one per VM")
	shapes := flag.String("shapes", "", "comma separated <vcpus>x<memory_mib> allowed for new VMs besides the image default, e.g. 2x4096,4x8192")
	previewDomain := flag.String("preview-domain", "localhost", "domain for port previews served at p<port>-<vm-id>.<domain>, empty disables")
	cgroupParent := flag.String("cgroup-parent", "sandbox", "cgroup v2 parent under /sys/fs/cgroup for per-VM cpu, memory and pids limits, empty disables")
	idleHibernate := flag.Duration("idle-hibernate", 30*time.Minute, "hibernate running VMs that show no guest activity for this long, 0 disables")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}

	shapeList, err := sandbox.ParseShapes(*shapes)
	if err != nil {
		log.Error("invalid -shapes", "err", err)
		os.Exit(2)
	}
	opts := sandbox.Options{HugePages: *hugePages, Base: *base, IdleHibernate: *idleHibernate, JailUIDBase: *jailUIDBase, Shapes: shapeList, CgroupParent: *cgroupParent}
	cfg := config{image: *image, stateDir: *stateDir, listen: *listen, adminSocket: *adminSocket, previewDomain: *previewDomain}
	if err := run(log, cfg, opts); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// fd 3: listener, fd 4: メモリファイル, orchestratorから継承
func runUffdHandler(log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet(sandbox.UffdHandlerCommand, flag.ExitOnError)
	fs.Parse(args)
	mem := os.NewFile(4, "snapshot-memory")
	if _, err := mem.Stat(); err != nil {
		return fmt.Errorf("fd 4 is not the snapshot memory file: %w", err)
	}
	l, err := net.FileListener(os.NewFile(3, "uffd-listener"))
	if err != nil {
		return err
	}
	ln, ok := l.(*net.UnixListener)
	if !ok {
		return errors.New("fd 3 is not a unix socket listener")
	}
	return uffd.Serve(context.Background(), ln, mem, log, uffd.Options{AcceptTimeout: time.Minute})
}

// ラッパー付与の先頭フラグを除外して判定
func subcommand(args []string, name string) ([]string, bool) {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			return args[i+1:], a == name
		}
	}
	return nil, false
}

type config struct {
	image         string
	stateDir      string
	listen        string
	adminSocket   string
	previewDomain string
}

const defaultAdminSocket = "/run/sandbox/admin.sock"

func run(log *slog.Logger, cfg config, opts sandbox.Options) error {
	if cfg.image == "" {
		return errors.New("-image is required")
	}
	origin := os.Getenv("SANDBOX_WEBAUTHN_ORIGIN")
	if origin == "" {
		return errors.New("SANDBOX_WEBAUTHN_ORIGIN is required, set it to the web UI origin such as https://sandbox.example.com")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("starting", "version", version, "image", cfg.image)
	// 状態読込前に二重起動を検出
	var adminLn net.Listener
	var err error
	if cfg.adminSocket != "" {
		if adminLn, err = listenAdminSocket(cfg.adminSocket); err != nil {
			return err
		}
		defer adminLn.Close()
	}
	m, err := sandbox.NewManager(ctx, cfg.image, cfg.stateDir, log, opts)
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
	s, err := api.New(m, auth, accounts, log, api.Options{WebAuthnOrigin: origin, PreviewDomain: cfg.previewDomain})
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              cfg.listen,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 2)
	go func() {
		log.Info("listening", "addr", cfg.listen, "state_dir", cfg.stateDir)
		errc <- srv.ListenAndServe()
	}()
	var adminSrv *http.Server
	if adminLn != nil {
		adminSrv = &http.Server{Handler: s.AdminSocketHandler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			log.Info("admin socket listening", "path", cfg.adminSocket)
			errc <- adminSrv.Serve(adminLn)
		}()
	}
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	// VMは停止せずAPIサーバのみ終了
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if adminSrv != nil {
		adminSrv.Shutdown(shutdownCtx)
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
		return nil, fmt.Errorf("admin socket %s is in use by another orchestrator", path)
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
	socket := fs.String("admin-socket", defaultAdminSocket, "unix socket of the running orchestrator")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: orchestrator enroll [-admin-socket path] <user>")
		fmt.Fprintln(fs.Output(), "prints a one-time link to add a passkey to an existing user")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	return adminRequest(*socket, "/enrollments/"+url.PathEscape(fs.Arg(0)), nil)
}

func runInvite(args []string) error {
	fs := flag.NewFlagSet("invite", flag.ExitOnError)
	socket := fs.String("admin-socket", defaultAdminSocket, "unix socket of the running orchestrator")
	role := fs.String("role", "user", "role of the invited user: admin or user")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: orchestrator invite [-admin-socket path] [-role admin|user]")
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
	return adminRequest(*socket, "/invitations", body)
}

// 管理用ソケットへPOST, 登録リンクを表示
func adminRequest(socket, path string, body []byte) error {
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
	var out struct {
		URL       string    `json:"url"`
		ExpiresAt time.Time `json:"expires_at"`
		Error     string    `json:"error"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return fmt.Errorf("orchestrator returned HTTP %d", res.StatusCode)
	}
	if res.StatusCode != http.StatusCreated {
		return errors.New(out.Error)
	}
	fmt.Println(out.URL)
	fmt.Fprintf(os.Stderr, "expires at %s\n", out.ExpiresAt.Local().Format(time.RFC3339))
	return nil
}
