package sandbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Service owns the current backend and can switch it while running, so the
// admin can choose runc / runsc / auto from the web UI instead of
// restarting this service with another environment variable.
type Service struct {
	mu   sync.RWMutex
	m    *Manager
	cfg  Config
	log  *slog.Logger
	mode string
}

// modeFile remembers a mode chosen from the web UI, so it survives a restart.
const modeFile = "sandbox_mode"

// NewService builds the backend for cfg.Mode, unless the admin already chose
// a mode in the web UI — that choice wins over the deployment default.
func NewService(ctx context.Context, cfg Config) (*Service, error) {
	mode := strings.TrimSpace(cfg.Mode)
	if saved := readMode(cfg.DataRoot); saved != "" {
		if cfg.Log != nil && saved != mode {
			cfg.Log.Info("using the sandbox mode chosen in the web UI", "mode", saved, "deployment_default", mode)
		}
		mode = saved
	}
	if mode == "native" {
		// The mode without containers is gone; one saved from an old install
		// runs in containers like a fresh one.
		if cfg.Log != nil {
			cfg.Log.Warn("sandbox mode native no longer exists; using auto")
		}
		mode = ModeAuto
	}
	if mode == "" {
		mode = ModeAuto
	}
	m, err := newManagerFor(ctx, cfg, mode)
	if err != nil {
		return nil, err
	}
	return &Service{m: m, cfg: cfg, log: cfg.Log, mode: mode}, nil
}

// Manager is the backend handling requests right now.
func (s *Service) Manager() *Manager {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.m
}

// Mode is the mode that was asked for (auto stays auto, whichever runtime it
// picked).
func (s *Service) Mode() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mode
}

// SetMode switches the backend and removes the containers the old one left.
func (s *Service) SetMode(ctx context.Context, mode string) error {
	mode = strings.TrimSpace(mode)
	if !ValidMode(mode) {
		return fmt.Errorf("%w: sandbox mode %q is not one of auto, runsc, runc", ErrInvalid, mode)
	}
	if mode == s.Mode() {
		return nil
	}
	m, err := newManagerFor(ctx, s.cfg, mode)
	if err != nil {
		return err
	}
	s.mu.Lock()
	old := s.m
	s.m, s.mode = m, mode
	s.mu.Unlock()
	if old != nil {
		old.Close()
	}
	if s.log != nil {
		s.log.Info("sandbox mode switched", "mode", mode, "status", m.Status(ctx))
	}
	if err := writeMode(s.cfg.DataRoot, mode); err != nil && s.log != nil {
		s.log.Warn("cannot remember the sandbox mode", "err", err)
	}
	return nil
}

// Close stops everything this service owns.
func (s *Service) Close() {
	s.mu.Lock()
	m := s.m
	s.mu.Unlock()
	if m != nil {
		m.Close()
	}
}

// Close removes the containers of a manager that is no longer used.
func (m *Manager) Close() {
	if m == nil || m.d == nil {
		return
	}
	m.mu.Lock()
	ids := make([]string, 0, len(m.boxes))
	for k, b := range m.boxes {
		ids = append(ids, b.id)
		delete(m.boxes, k)
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.d.remove(context.Background(), id)
	}
}

func modePath(root string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	return filepath.Join(root, modeFile)
}

func readMode(root string) string {
	p := modePath(root)
	if p == "" {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	mode := strings.TrimSpace(string(b))
	if !ValidMode(mode) {
		return ""
	}
	return mode
}

func writeMode(root, mode string) error {
	p := modePath(root)
	if p == "" {
		return errors.New("no data root to remember the mode in")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(mode+"\n"), 0o644)
}
