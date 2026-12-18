package toolcfg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/secret"
	"github.com/minbx/collegent/internal/store"
)

type memSettings struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (s *memSettings) GetSetting(_ context.Context, key string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.m[key]
	if !ok {
		return store.ErrNotFound
	}
	return json.Unmarshal(raw, v)
}

func (s *memSettings) PutSetting(_ context.Context, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = raw
	return nil
}

func newManager(t *testing.T, st *memSettings) *Manager {
	t.Helper()
	box, err := secret.New("test-secret-test-secret-test-secret")
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(context.Background(), st, box, "http://searxng:8080", "http://fetcher:3001", nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDefaultsAndResearchSnapshot(t *testing.T) {
	m := newManager(t, &memSettings{m: map[string][]byte{}})
	bs := m.Backends()
	if len(bs) != 1 || bs[0].ID != "searxng" || bs[0].BaseURL != "http://searxng:8080" {
		t.Fatalf("seeded backends = %+v", bs)
	}
	kit, err := m.Research()
	if err != nil {
		t.Fatal(err)
	}
	ts, snap := kit.Tools, kit.Snapshot
	if len(ts) != 2 || snap.Backend == nil || snap.Backend.ID != "searxng" || snap.Settings.FetchMaxChars != 12000 {
		t.Fatalf("tools=%d snap=%+v", len(ts), snap)
	}

	s := m.Settings()
	s.SearchEnabled, s.MaxCallsPerRun = false, 5
	// A blocked entry keeps its path: it blocks only that part of the site.
	s.BlockedDomains = []string{"https://www.Example.com/x/", " ", "example.com"}
	s.BlockedSearchTerms = []string{" writeup ", "", "WriteUp", "DUCTF"}
	saved, err := m.SaveSettings(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(saved.BlockedDomains, ",") != "www.example.com/x,example.com" {
		t.Errorf("domains = %v", saved.BlockedDomains)
	}
	if strings.Join(saved.BlockedSearchTerms, ",") != "writeup,DUCTF" {
		t.Errorf("terms = %v", saved.BlockedSearchTerms)
	}
	kit, _ = m.Research()
	ts, snap = kit.Tools, kit.Snapshot
	if len(ts) != 1 || ts[0].Spec().Name != "web_fetch" || snap.Backend != nil {
		t.Fatalf("search disabled: tools=%d snap=%+v", len(ts), snap)
	}
}

func TestSettingsValidation(t *testing.T) {
	m := newManager(t, &memSettings{m: map[string][]byte{}})
	for name, mod := range map[string]func(*core.ToolSettings){
		"results": func(s *core.ToolSettings) { s.SearchMaxResults = 50 },
		"chars":   func(s *core.ToolSettings) { s.FetchMaxChars = 10 },
		"calls":   func(s *core.ToolSettings) { s.MaxCallsPerRun = -1 },
		"backend": func(s *core.ToolSettings) { s.SearchBackend = "nope" },
		"domain":  func(s *core.ToolSettings) { s.AllowedDomains = []string{"not a domain"} },
		"disk":    func(s *core.ToolSettings) { s.SandboxDiskMB = 20 },
	} {
		s := m.Settings()
		mod(&s)
		if _, err := m.SaveSettings(context.Background(), s); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	// 0 means no storage limit, and stays 0.
	s := m.Settings()
	s.SandboxDiskMB = 0
	got, err := m.SaveSettings(context.Background(), s)
	if err != nil || got.SandboxDiskMB != 0 {
		t.Fatalf("disk 0: got %d, %v; want 0 (no limit)", got.SandboxDiskMB, err)
	}
}

func TestBackendKeysAreSealedAndRequired(t *testing.T) {
	st := &memSettings{m: map[string][]byte{}}
	m := newManager(t, st)
	ctx := context.Background()
	b := core.SearchBackend{ID: "brave", Name: "Brave", Kind: core.SearchBrave, Method: "POST", ResultsPath: "ignored"}
	saved, err := m.SaveBackend(ctx, BackendInput{Backend: b}, true)
	if err != nil {
		t.Fatal(err)
	}
	if saved.HasKey || saved.ResultsPath != "" {
		t.Fatalf("preset fields must be cleared and no key set: %+v", saved)
	}
	s := m.Settings()
	s.SearchBackend = "brave"
	if _, err := m.SaveSettings(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Research(); err == nil || !strings.Contains(err.Error(), "API Key") {
		t.Fatalf("a keyless Brave backend must block runs: %v", err)
	}

	if _, err := m.SaveBackend(ctx, BackendInput{Backend: b, KeyAction: KeySet, APIKey: "brv-super-secret-1234"}, false); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(st.m[keyBackends], []byte("brv-super-secret")) {
		t.Fatal("the key must be stored encrypted")
	}
	view := m.Backends()[1]
	if !view.HasKey || view.KeyHint == "" {
		t.Fatalf("view = %+v", view)
	}
	if kit, err := m.Research(); err != nil || kit.Snapshot.Backend.Kind != core.SearchBrave {
		t.Fatalf("research: %v %+v", err, kit.Snapshot)
	}

	// A restart decrypts the key again.
	m2 := newManager(t, st)
	if _, key, _ := m2.backend("brave"); key != "brv-super-secret-1234" {
		t.Fatalf("reloaded key = %q", key)
	}

	if err := m.DeleteBackend(ctx, "brave"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("deleting the default backend must be refused: %v", err)
	}
	if err := m.DeleteBackend(ctx, "searxng"); err != nil {
		t.Fatal(err)
	}
}

func TestCustomBackendValidation(t *testing.T) {
	m := newManager(t, &memSettings{m: map[string][]byte{}})
	ctx := context.Background()
	base := core.SearchBackend{ID: "c", Name: "C", Kind: core.SearchCustom, BaseURL: "https://api.example/s?q={query}", URLField: "link"}
	for name, mod := range map[string]func(*core.SearchBackend){
		"no query":   func(b *core.SearchBackend) { b.BaseURL = "https://api.example/s" },
		"method":     func(b *core.SearchBackend) { b.Method = "PUT" },
		"url field":  func(b *core.SearchBackend) { b.URLField = "" },
		"bad header": func(b *core.SearchBackend) { b.Headers = map[string]string{"Bad Header": "x"} },
		"bad path":   func(b *core.SearchBackend) { b.ResultsPath = "a[0]" },
		"scheme":     func(b *core.SearchBackend) { b.BaseURL = "ftp://x/{query}" },
		"id":         func(b *core.SearchBackend) { b.ID = "Bad ID" },
	} {
		b := base
		mod(&b)
		if _, err := m.SaveBackend(ctx, BackendInput{Backend: b}, true); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	if _, err := m.SaveBackend(ctx, BackendInput{Backend: base}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SaveBackend(ctx, BackendInput{Backend: base}, true); !errors.Is(err, ErrInvalid) {
		t.Fatal("duplicate ID must be refused")
	}
}
