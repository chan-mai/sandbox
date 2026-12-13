package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/chan-mai/sandbox/orchestrator/internal/egress"
	"github.com/chan-mai/sandbox/orchestrator/internal/node"
	"github.com/chan-mai/sandbox/orchestrator/internal/nodeapi"
	"github.com/chan-mai/sandbox/orchestrator/internal/sandbox"
	"github.com/chan-mai/sandbox/orchestrator/internal/schema"
	"github.com/chan-mai/sandbox/orchestrator/internal/selfupdate"
	"github.com/chan-mai/sandbox/orchestrator/internal/uffd"
)

// リリース時に-ldflags -Xで設定
var version = "dev"

const (
	defaultStateDir = "/var/lib/sandbox"
	imageRepo       = "ghcr.io/chan-mai/sandbox-image"
)

var errRestart = errors.New("restart requested")

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if len(os.Args) > 1 && os.Args[1] == sandbox.JailExecCommand {
		err := sandbox.RunJailExec(os.Args[2:])
		log.Error("jail exec failed", "err", err)
		os.Exit(1)
	}
	if rest, ok := subcommand(os.Args[1:], "join"); ok {
		if err := runJoin(rest); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == egress.ProxyCommand {
		if err := runEgressProxy(log, os.Args[2:]); err != nil {
			log.Error("egress proxy failed", "err", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == sandbox.UffdHandlerCommand {
		if err := runUffdHandler(log, os.Args[2:]); err != nil {
			log.Error("uffd handler failed", "err", err)
			os.Exit(1)
		}
		return
	}

	image := flag.String("image", "", "guest image: a local directory (path starting with / or .) or an OCI reference such as "+imageRepo+":1.0.0, defaults to "+imageRepo+":<orchestrator version>")
	stateDir := flag.String("state-dir", defaultStateDir, "directory for VM and snapshot data (must be on btrfs)")
	hugePages := flag.String("huge-pages", "2M", "machine-config huge_pages for new VMs: None, Transparent, 2M or empty for the value in image.json")
	base := flag.Bool("base", true, "create new VMs by restoring a base snapshot built in the background at startup")
	jailUIDBase := flag.Int("jail-uid-base", 900000, "first uid/gid assigned to jailed firecracker processes, one per VM")
	shapes := flag.String("shapes", "", "comma separated <vcpus>x<memory_mib> allowed for new VMs besides the image default, e.g. 2x4096,4x8192")
	cgroupParent := flag.String("cgroup-parent", "sandbox", "cgroup v2 parent under /sys/fs/cgroup for per-VM cpu, memory and pids limits, empty disables")
	idleHibernate := flag.Duration("idle-hibernate", 30*time.Minute, "hibernate running VMs that show no guest activity for this long, 0 disables")
	minFreeDisk := flag.Int64("min-free-disk-gib", 10, "refuse to create VMs, snapshots, hibernation images and image generations when less than this many GiB would remain free in -state-dir, 0 disables")
	deleteUnused := flag.Duration("delete-unused", 30*24*time.Hour, "delete stopped or hibernated VMs and snapshots not used for this long, 0 disables")
	selfUpdate := flag.Bool("self-update", true, "replace this executable with the gateway's release when the gateway asks, ignored with -image or when the executable is not writable")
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
	opts := sandbox.Options{HugePages: *hugePages, Base: *base, IdleHibernate: *idleHibernate, DeleteUnused: *deleteUnused, MinFreeDisk: *minFreeDisk << 30, JailUIDBase: *jailUIDBase, Shapes: shapeList, CgroupParent: *cgroupParent}
	err = run(log, *image, *stateDir, opts, *selfUpdate)
	if errors.Is(err, errRestart) {
		err = reexec(log)
	}
	if err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// 置換後の実行ファイルを同じ引数で起動
func reexec(log *slog.Logger) error {
	exe, err := executable()
	if err != nil {
		return err
	}
	log.Info("restarting", "exe", exe)
	return syscall.Exec(exe, os.Args, os.Environ())
}

func executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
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

// orchestratorから起動, 終了後も継続
func runEgressProxy(log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet(egress.ProxyCommand, flag.ExitOnError)
	control := fs.String("control", "", "unix socket for the control API")
	dns := fs.String("dns-upstream", "", "upstream DNS server host:port, defaults to the first nameserver in /etc/resolv.conf")
	ver := fs.String("version", version, "identity reported to the orchestrator")
	fs.Parse(args)
	if *control == "" {
		return errors.New("-control is required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return egress.RunProxy(ctx, log, *control, *dns, *ver)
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

func nodeDir(stateDir string) string { return filepath.Join(stateDir, "node") }

func run(log *slog.Logger, image, stateDir string, opts sandbox.Options, selfUpdate bool) error {
	// イメージ固定時の更新はバージョン不一致
	selfUpdate = selfUpdate && image == "" && version != "dev"
	if image == "" {
		if version == "dev" {
			return errors.New("-image is required for a development build")
		}
		image = imageRepo + ":" + version
	}
	// 状態読込前に二重起動を検出
	unlock, err := lockStateDir(stateDir)
	if err != nil {
		return err
	}
	defer unlock()
	if err := schema.Ensure(stateDir, nil); err != nil {
		return err
	}
	id, err := node.Load(nodeDir(stateDir), log)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var updater *selfupdate.Updater
	if selfUpdate {
		exe, err := executable()
		if err != nil {
			return err
		}
		if selfupdate.Supported(exe) {
			updater = selfupdate.New(exe, selfupdate.SigstoreVerifier(filepath.Join(stateDir, "sigstore")))
		} else {
			log.Info("self update disabled, executable is not replaceable", "exe", exe)
		}
	}
	log.Info("starting", "version", version, "image", image, "node", id.NodeID, "gateway", id.Gateway)
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// 実行ファイル変更時はプロキシを再起動
	eg, err := egress.NewController(exe, filepath.Join(stateDir, "egress"), version+"@"+exe, log)
	if err != nil {
		return err
	}
	opts.Egress = eg
	m, err := sandbox.NewManager(ctx, image, stateDir, log, opts)
	if err != nil {
		return err
	}
	if err := eg.Start(ctx); err != nil {
		return err
	}
	api := nodeapi.New(m, eg, log, version)
	if updater != nil {
		api.EnableUpdate(updater, func() { cancel(errRestart) })
	}
	// VMは停止せずトンネルのみ終了
	if err := id.Run(ctx, api.Handler()); err != nil {
		return err
	}
	if errors.Is(context.Cause(ctx), errRestart) {
		return errRestart
	}
	return nil
}

func lockStateDir(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "orchestrator.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("state directory %s is in use by another orchestrator", dir)
	}
	return func() { f.Close() }, nil
}

func runJoin(args []string) error {
	fs := flag.NewFlagSet("join", flag.ExitOnError)
	stateDir := fs.String("state-dir", defaultStateDir, "state directory of the orchestrator")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: orchestrator join [-state-dir dir] <gateway host:port> <token>")
		fmt.Fprintln(fs.Output(), "registers this host with a gateway using a token from the gateway's Nodes page")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() != 2 {
		fs.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	id, err := node.Join(ctx, nodeDir(*stateDir), fs.Arg(0), fs.Arg(1))
	if err != nil {
		return err
	}
	fmt.Printf("joined gateway %s as node %s (%s)\n", id.Gateway, id.Name, id.NodeID)
	fmt.Println("restart the orchestrator to connect")
	return nil
}
