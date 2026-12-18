// Package settings owns model endpoint configuration: it persists endpoints
// in the database (API keys encrypted), seeds presets on first start, keeps
// a decrypted in-memory copy for the orchestrator and enforces per-endpoint
// concurrency limits.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/secret"
	"github.com/minbx/collegent/internal/store"
)

var (
	ErrNotFound = errors.New("endpoint not found")
	ErrInvalid  = errors.New("invalid endpoint")
)

// View is what clients see: never the key itself.
type View struct {
	config.Endpoint
	HasKey  bool   `json:"has_key"`
	KeyHint string `json:"key_hint"`
}

// KeyAction says what to do with the stored API key on save.
type KeyAction string

const (
	KeyKeep  KeyAction = "keep"
	KeySet   KeyAction = "set"
	KeyClear KeyAction = "clear"
)

type Input struct {
	Endpoint  config.Endpoint
	KeyAction KeyAction
	APIKey    string
}

type Registry struct {
	store *store.Store
	box   *secret.Box
	log   *slog.Logger

	mu    sync.RWMutex
	eps   map[string]config.Endpoint // decrypted
	hints map[string]string
	order []string
	sems  map[string]chan struct{}
}

func New(ctx context.Context, st *store.Store, box *secret.Box, presetsFile string, log *slog.Logger) (*Registry, error) {
	r := &Registry{store: st, box: box, log: log, sems: map[string]chan struct{}{}}
	n, err := st.CountEndpoints(ctx)
	if err != nil {
		return nil, err
	}
	if n == 0 && presetsFile != "" {
		if err := r.seed(ctx, presetsFile); err != nil {
			log.Warn("could not import endpoint presets", "file", presetsFile, "err", err)
		}
	}
	return r, r.Reload(ctx)
}

func (r *Registry) seed(ctx context.Context, file string) error {
	presets, err := config.LoadEndpoints(file)
	if err != nil {
		return err
	}
	for i, ep := range presets {
		row, err := toRow(ep, i)
		if err != nil {
			return err
		}
		if err := r.store.UpsertEndpointRow(ctx, row); err != nil {
			return err
		}
		if ep.APIKey != "" {
			if err := r.setKey(ctx, ep.ID, ep.APIKey); err != nil {
				return err
			}
		}
	}
	r.log.Info("imported endpoint presets", "count", len(presets))
	return nil
}

func toRow(ep config.Endpoint, position int) (store.EndpointRow, error) {
	headers, err := json.Marshal(nonNilMap(ep.Headers))
	if err != nil {
		return store.EndpointRow{}, err
	}
	models := ep.Models
	if models == nil {
		models = []config.Model{}
	}
	rawModels, err := json.Marshal(models)
	if err != nil {
		return store.EndpointRow{}, err
	}
	return store.EndpointRow{
		ID: ep.ID, Name: ep.Name, Protocol: string(ep.Protocol), BaseUrl: ep.BaseURL, Headers: headers,
		MaxConcurrency: int32(ep.MaxConcurrency), FirstParty: ep.FirstParty, RefusalFallback: ep.RefusalFallback,
		Models: rawModels, Position: int32(position), SessionHeader: ep.SessionHeader,
		Billing: ep.BillingMode(), MonthlyFee: ep.MonthlyFee,
	}, nil
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func (r *Registry) setKey(ctx context.Context, id, key string) error {
	enc, err := r.box.Seal(key, id)
	if err != nil {
		return err
	}
	return r.store.SetEndpointKey(ctx, id, enc, secret.Hint(key))
}

// Reload refreshes the in-memory copy from the database.
func (r *Registry) Reload(ctx context.Context) error {
	rows, err := r.store.ListEndpointRows(ctx)
	if err != nil {
		return err
	}
	eps := map[string]config.Endpoint{}
	hints := map[string]string{}
	order := make([]string, 0, len(rows))
	for _, row := range rows {
		ep := config.Endpoint{
			ID: row.ID, Name: row.Name, Protocol: config.Protocol(row.Protocol), BaseURL: row.BaseUrl,
			MaxConcurrency: int(row.MaxConcurrency), FirstParty: row.FirstParty, RefusalFallback: row.RefusalFallback,
			SessionHeader: row.SessionHeader, Billing: row.Billing, MonthlyFee: row.MonthlyFee,
		}
		_ = json.Unmarshal(row.Headers, &ep.Headers)
		_ = json.Unmarshal(row.Models, &ep.Models)
		if len(row.ApiKeyEnc) > 0 {
			key, err := r.box.Open(row.ApiKeyEnc, row.ID)
			if err != nil {
				r.log.Error("cannot decrypt API key; re-enter it in settings", "endpoint", row.ID, "err", err)
			} else {
				ep.APIKey = key
				hints[row.ID] = row.ApiKeyHint
			}
		}
		if ep.MaxConcurrency <= 0 {
			ep.MaxConcurrency = 4
		}
		eps[ep.ID] = ep
		order = append(order, ep.ID)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, ep := range eps {
		if sem, ok := r.sems[id]; !ok || cap(sem) != ep.MaxConcurrency {
			// In-flight calls release into the channel they acquired from.
			r.sems[id] = make(chan struct{}, ep.MaxConcurrency)
		}
	}
	r.eps, r.hints, r.order = eps, hints, order
	return nil
}

func (r *Registry) Get(id string) (config.Endpoint, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ep, ok := r.eps[id]
	return ep, ok
}

func (r *Registry) List() []config.Endpoint {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]config.Endpoint, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.eps[id])
	}
	return out
}

func (r *Registry) Views() []View {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]View, 0, len(r.order))
	for _, id := range r.order {
		ep := r.eps[id]
		key := ep.APIKey
		ep.APIKey = ""
		out = append(out, View{Endpoint: ep, HasKey: key != "", KeyHint: r.hints[id]})
	}
	return out
}

// Acquire waits for a concurrency slot on the endpoint.
func (r *Registry) Acquire(ctx context.Context, id string) (func(), error) {
	r.mu.RLock()
	sem, ok := r.sems[id]
	r.mu.RUnlock()
	if !ok {
		return nil, ErrNotFound
	}
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var (
	idPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	headerName   = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	fieldPattern = regexp.MustCompile(`^[a-z_]{1,40}$`)
)

// Validate normalises and checks an endpoint definition.
func Validate(ep *config.Endpoint) error {
	ep.ID = strings.TrimSpace(ep.ID)
	ep.Name = strings.TrimSpace(ep.Name)
	ep.BaseURL = strings.TrimRight(strings.TrimSpace(ep.BaseURL), "/")
	switch {
	case !idPattern.MatchString(ep.ID):
		return fmt.Errorf("%w: The ID may contain only lowercase letters, digits and -, at most 40 characters", ErrInvalid)
	case ep.Name == "":
		return fmt.Errorf("%w: The name is required", ErrInvalid)
	case !config.ValidProtocol(ep.Protocol):
		return fmt.Errorf("%w: Unsupported protocol %q", ErrInvalid, ep.Protocol)
	case ep.Protocol == config.ProtoOpenAIChat && ep.BaseURL == "":
		return fmt.Errorf("%w: The openai-chat protocol needs a Base URL", ErrInvalid)
	case ep.BaseURL != "" && !strings.HasPrefix(ep.BaseURL, "https://") && !strings.HasPrefix(ep.BaseURL, "http://"):
		return fmt.Errorf("%w: The Base URL must start with http:// or https://", ErrInvalid)
	}
	switch ep.Billing {
	case "", config.BillingUsage, config.BillingSubscription:
	default:
		return fmt.Errorf("%w: Invalid billing", ErrInvalid)
	}
	if ep.MonthlyFee < 0 || ep.MonthlyFee > 100000 {
		return fmt.Errorf("%w: Invalid monthly fee", ErrInvalid)
	}
	ep.SessionHeader = strings.TrimSpace(ep.SessionHeader)
	if ep.SessionHeader != "" && !headerName.MatchString(ep.SessionHeader) {
		return fmt.Errorf("%w: Invalid session header name", ErrInvalid)
	}
	for k := range ep.Headers {
		if !headerName.MatchString(k) {
			return fmt.Errorf("%w: Invalid header name %q", ErrInvalid, k)
		}
	}
	if ep.MaxConcurrency <= 0 || ep.MaxConcurrency > 64 {
		ep.MaxConcurrency = 4
	}
	seen := map[string]bool{}
	clean := ep.Models[:0]
	for _, m := range ep.Models {
		m.ID = strings.TrimSpace(m.ID)
		if m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		if m.Protocol != "" && !config.ValidProtocol(m.Protocol) {
			return fmt.Errorf("%w: Protocol %[2]q of model %[1]s is not supported", ErrInvalid, m.ID, m.Protocol)
		}
		proto := m.Protocol
		if proto == "" {
			proto = ep.Protocol
		}
		switch {
		case proto == config.ProtoMock:
			m.Effort = ""
		case config.ValidEffort(proto, m.Effort):
		default:
			return fmt.Errorf("%w: Reasoning effort %[2]q of model %[1]s is not valid for this protocol", ErrInvalid, m.ID, m.Effort)
		}
		m.BaseURL = strings.TrimRight(strings.TrimSpace(m.BaseURL), "/")
		m.ReasoningField = strings.TrimSpace(m.ReasoningField)
		if m.ReasoningField != "" && !fieldPattern.MatchString(m.ReasoningField) {
			return fmt.Errorf("%w: The reasoning field name of model %s is invalid", ErrInvalid, m.ID)
		}
		clean = append(clean, m)
	}
	ep.Models = clean
	if ep.Models == nil {
		ep.Models = []config.Model{}
	}
	return nil
}

// Save creates or updates an endpoint.
func (r *Registry) Save(ctx context.Context, in Input, create bool) error {
	ep := in.Endpoint
	if err := Validate(&ep); err != nil {
		return err
	}
	_, exists := r.Get(ep.ID)
	if create && exists {
		return fmt.Errorf("%w: ID %q already exists", ErrInvalid, ep.ID)
	}
	if !create && !exists {
		return ErrNotFound
	}
	position := len(r.List())
	if exists {
		for i, id := range r.order {
			if id == ep.ID {
				position = i
			}
		}
	}
	row, err := toRow(ep, position)
	if err != nil {
		return err
	}
	if err := r.store.UpsertEndpointRow(ctx, row); err != nil {
		return err
	}
	switch in.KeyAction {
	case KeySet:
		key := strings.TrimSpace(in.APIKey)
		if key == "" {
			return fmt.Errorf("%w: The API key is required", ErrInvalid)
		}
		if err := r.setKey(ctx, ep.ID, key); err != nil {
			return err
		}
	case KeyClear:
		if err := r.store.SetEndpointKey(ctx, ep.ID, nil, ""); err != nil {
			return err
		}
	}
	return r.Reload(ctx)
}

func (r *Registry) Delete(ctx context.Context, id string) error {
	if _, ok := r.Get(id); !ok {
		return ErrNotFound
	}
	if err := r.store.DeleteEndpoint(ctx, id); err != nil {
		return err
	}
	return r.Reload(ctx)
}

// SortedModelIDs is a helper for UIs.
func SortedModelIDs(ep config.Endpoint) []string {
	ids := make([]string, 0, len(ep.Models))
	for _, m := range ep.Models {
		ids = append(ids, m.ID)
	}
	sort.Strings(ids)
	return ids
}
