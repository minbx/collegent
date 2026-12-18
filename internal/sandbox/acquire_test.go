package sandbox

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeDockerd answers container create, start and remove on a unix socket,
// slowly enough for concurrent creates to overlap; a second container of the
// same name is a 409, as with Docker.
func fakeDockerd(t *testing.T) (socket string, creates, removes *atomic.Int32) {
	t.Helper()
	socket = filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	creates, removes = &atomic.Int32{}, &atomic.Int32{}
	var mu sync.Mutex
	names := map[string]bool{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/create"):
			time.Sleep(50 * time.Millisecond)
			name := r.URL.Query().Get("name")
			mu.Lock()
			taken := names[name]
			names[name] = true
			mu.Unlock()
			if taken {
				http.Error(w, `{"message":"name in use"}`, http.StatusConflict)
				return
			}
			creates.Add(1)
			_, _ = w.Write([]byte(`{"Id":"` + name + `"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete:
			removes.Add(1)
			mu.Lock()
			delete(names, strings.TrimPrefix(r.URL.Path[strings.LastIndex(r.URL.Path, "/"):], "/"))
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return socket, creates, removes
}

// An agent's first commands sent together share one new container: each
// creating its own collided on the name, and the loser removed the winner's
// container as a leftover from a crash.
func TestConcurrentFirstCommandsShareOneContainer(t *testing.T) {
	socket, creates, removes := fakeDockerd(t)
	m := &Manager{cfg: Config{DataRoot: t.TempDir(), Image: "x", Log: slog.New(slog.DiscardHandler)}, d: newDocker(socket), volume: "vol", runtime: "runc",
		boxes: map[string]*box{}, creating: map[string]chan struct{}{}, freed: make(chan struct{}, 1)}
	w := Who{Run: "run-0123456789ab", Agent: "member-3", Access: AccessMember}
	var wg sync.WaitGroup
	got := make([]*box, 10)
	errs := make([]error, 10)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], errs[i] = m.acquire(context.Background(), w, Limits{MaxContainers: 4})
		}()
	}
	wg.Wait()
	for i := range got {
		if errs[i] != nil {
			t.Fatalf("call %d: %v", i, errs[i])
		}
		if got[i] != got[0] {
			t.Fatalf("call %d got another container", i)
		}
	}
	if creates.Load() != 1 || removes.Load() != 0 {
		t.Fatalf("containers created %d, removed %d; want 1 and 0", creates.Load(), removes.Load())
	}
	if got[0].busy != 10 {
		t.Fatalf("busy = %d, want 10", got[0].busy)
	}
}
