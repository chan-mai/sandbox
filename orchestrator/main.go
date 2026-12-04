package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/chan-mai/sandbox-image/orchestrator/internal/api"
	"github.com/chan-mai/sandbox-image/orchestrator/internal/sandbox"
)

func main() {
	imagePath := flag.String("image", "", "path to image.json built by the flake package \"image\"")
	stateDir := flag.String("state-dir", "/var/lib/sandbox", "directory for VM and snapshot data (must be on btrfs)")
	listen := flag.String("listen", "127.0.0.1:7070", "HTTP API listen address")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log, *imagePath, *stateDir, *listen); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, imagePath, stateDir, listen string) error {
	if imagePath == "" {
		return errors.New("-image is required")
	}
	img, err := sandbox.LoadImage(imagePath)
	if err != nil {
		return err
	}
	m, err := sandbox.NewManager(img, stateDir, log)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              listen,
		Handler:           api.New(m, log),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", listen, "image", imagePath, "state_dir", stateDir)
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
