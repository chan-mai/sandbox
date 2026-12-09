package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	listen := flag.String("listen", "/run/sandbox-agent/agent.sock", "unix socket path to serve the agent API on")
	shell := flag.String("shell", "/bin/sh", "login shell used for exec and pty sessions")
	home := flag.String("home", "/root", "HOME and default working directory of commands")
	display := flag.String("display", ":0", "DISPLAY passed to commands")
	xdotool := flag.String("xdotool", "xdotool", "xdotool binary for pointer and keyboard input")
	ffmpeg := flag.String("ffmpeg", "ffmpeg", "ffmpeg binary with x11grab for screenshots and recordings")
	xclip := flag.String("xclip", "xclip", "xclip binary for pasting text through the clipboard")
	recordingsDir := flag.String("recordings-dir", "", "directory for desktop recordings, defaults under -home")
	envFile := flag.String("env-file", "/root/.config/sandbox-agent/env.json", "file storing VM environment variables, kept across reboots")
	envApplied := flag.String("env-applied", "/run/sandbox-env/applied", "marker created after the desktop session received VM environment variables in this boot")
	systemctl := flag.String("systemctl", "systemctl", "systemctl binary for desktop session environment")
	desktopUnits := flag.String("desktop-units", "", "comma separated user:unit pairs whose user manager receives VM environment variables")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	if err := os.Remove(*listen); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Error("remove stale socket", "err", err)
		os.Exit(1)
	}
	ln, err := net.Listen("unix", *listen)
	if err != nil {
		log.Error("listen", "err", err)
		os.Exit(1)
	}
	if err := os.Chmod(*listen, 0o600); err != nil {
		log.Error("chmod socket", "err", err)
		os.Exit(1)
	}

	units, err := parseDesktopUnits(*desktopUnits)
	if err != nil {
		log.Error("parse -desktop-units", "err", err)
		os.Exit(1)
	}
	envs, err := loadEnvStore(*envFile)
	if err != nil {
		log.Error("load environment variables", "err", err)
		os.Exit(1)
	}

	cg, err := selfCgroup()
	if err != nil {
		log.Error("resolve cgroup", "err", err)
		os.Exit(1)
	}
	s := &server{cfg: config{
		Shell:         *shell,
		Home:          *home,
		Display:       *display,
		JobsCgroup:    cg,
		Xdotool:       *xdotool,
		FFmpeg:        *ffmpeg,
		Xclip:         *xclip,
		RecordingsDir: *recordingsDir,
		Inhibitors:    busctlInhibitors,
		Systemctl:     *systemctl,
		DesktopUnits:  units,
		EnvApplied:    *envApplied,
	}, log: log, envs: envs}
	s.adoptRecordings()
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go s.restoreDesktopEnv(ctx)
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	log.Info("listening", "socket", *listen)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("serve", "err", err)
		os.Exit(1)
	}
}
