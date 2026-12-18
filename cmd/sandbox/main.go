// Command sandbox runs agents' sandboxes: one locked-down container per
// agent and run. It is the only service with access to the Docker socket.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/minbx/collegent/internal/health"
	"github.com/minbx/collegent/internal/sandbox"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	health.RunIfRequested("http://127.0.0.1:3002/healthz")
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var svc *sandbox.Service
	var err error
	// Docker may still be settling right after a restart.
	for i := 0; i < 10; i++ {
		ictx, cancel := context.WithTimeout(ctx, 15*time.Second)
		svc, err = sandbox.NewService(ictx, sandbox.Config{
			DataRoot: env("SANDBOX_DATA", "/data"),
			Socket:   env("DOCKER_SOCKET", "/var/run/docker.sock"),
			Image:    env("SANDBOX_IMAGE", "collegent-sandbox-runtime:1"),
			Mode:     env("SANDBOX_MODE", "auto"),
			Log:      log,
		})
		cancel()
		if err == nil {
			break
		}
		log.Warn("sandbox service not ready", "err", err)
		time.Sleep(3 * time.Second)
	}
	if err != nil {
		log.Error("sandbox service failed", "err", err)
		os.Exit(1)
	}
	defer svc.Close()
	log.Info("sandbox ready", "mode", svc.Mode(), "status", svc.Manager().Status(ctx))

	srv := &http.Server{Addr: env("SANDBOX_ADDR", ":3002"), Handler: sandbox.Handler(svc, log), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("listen", "err", err)
		os.Exit(1)
	}
}
