package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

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
	tokenFile := flag.String("token-file", "", "file holding the API bearer token, generated if missing (default: <state-dir>/api-token)")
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

	if *tokenFile == "" {
		*tokenFile = filepath.Join(*stateDir, "api-token")
	}
	shapeList, err := sandbox.ParseShapes(*shapes)
	if err != nil {
		log.Error("invalid -shapes", "err", err)
		os.Exit(2)
	}
	opts := sandbox.Options{HugePages: *hugePages, Base: *base, IdleHibernate: *idleHibernate, JailUIDBase: *jailUIDBase, Shapes: shapeList, CgroupParent: *cgroupParent}
	if err := run(log, *image, *stateDir, *listen, *tokenFile, *previewDomain, opts); err != nil {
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

func run(log *slog.Logger, image, stateDir, listen, tokenFile, previewDomain string, opts sandbox.Options) error {
	if image == "" {
		return errors.New("-image is required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("starting", "version", version, "image", image)
	m, err := sandbox.NewManager(ctx, image, stateDir, log, opts)
	if err != nil {
		return err
	}
	auth, err := api.LoadAuth(tokenFile)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              listen,
		Handler:           api.New(m, auth, log, previewDomain),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", listen, "state_dir", stateDir)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	// VMは停止せずAPIサーバのみ終了
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
