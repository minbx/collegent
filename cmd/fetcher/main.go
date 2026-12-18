// Command fetcher serves POST /fetch for the agent web_fetch tool.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/minbx/collegent/internal/fetcher"
	"github.com/minbx/collegent/internal/health"
)

func main() {
	health.RunIfRequested("http://127.0.0.1:3001/healthz")
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	addr := os.Getenv("FETCHER_ADDR")
	if addr == "" {
		addr = ":3001"
	}
	f := fetcher.New()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("POST /fetch", func(w http.ResponseWriter, r *http.Request) {
		var req fetcher.Request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		start := time.Now()
		resp := f.Fetch(r.Context(), req.URL)
		log.Info("fetch", "url", req.URL, "status", resp.Status, "chars", len(resp.Text),
			"error", resp.Error, "ms", time.Since(start).Milliseconds())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})

	// Raw download for agents' sandboxes: the body is the file itself;
	// metadata travels in headers. Errors are JSON with status 422.
	mux.HandleFunc("POST /download", func(w http.ResponseWriter, r *http.Request) {
		var req fetcher.Request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		start := time.Now()
		d, err := f.Download(r.Context(), req.URL)
		log.Info("download", "url", req.URL, "bytes", len(d.Data), "error", err, "ms", time.Since(start).Milliseconds())
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Final-URL", d.FinalURL)
		w.Header().Set("X-Content-Type", d.ContentType)
		w.Header().Set("X-Filename", url.QueryEscape(d.Filename))
		_, _ = w.Write(d.Data)
	})

	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Info("fetcher listening", "addr", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("listen", "err", err)
		os.Exit(1)
	}
}
