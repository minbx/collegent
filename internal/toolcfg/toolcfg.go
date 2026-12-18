// Package toolcfg owns the admin-editable configuration of the research
// tools: their parameters and the search backends (API keys encrypted). It
// builds the tool set for each run together with the snapshot the run
// stores.
package toolcfg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/secret"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

var (
	ErrInvalid  = errors.New("invalid tool configuration")
	ErrNotFound = errors.New("search backend not found")
)

const (
	keySettings = "tool_settings"
	keyBackends = "search_backends"
)

// Store is the persistence the manager needs.
type Store interface {
	GetSetting(ctx context.Context, key string, v any) error
	PutSetting(ctx context.Context, key string, v any) error
}

// stored is a backend as persisted: the public fields plus the sealed key.
type stored struct {
	core.SearchBackend
	KeyEnc []byte `json:"key_enc,omitempty"`
}

type Manager struct {
	st         Store
	box        *secret.Box
	log        *slog.Logger
	fetcherURL string
	sources    tools.SourceStore

	mu       sync.RWMutex
	settings core.ToolSettings
	backends []stored
	keys     map[string]string // decrypted, by backend ID
}

// sandboxDefaults fills the sandbox fields of settings saved before
// sandboxes existed (all zero).
func sandboxDefaults(s core.ToolSettings) core.ToolSettings {
	if s.SandboxMemoryMB == 0 {
		s.SandboxEnabled = true
		s.SandboxMemoryMB, s.SandboxCPUs, s.SandboxTimeoutSec, s.SandboxDiskMB, s.SandboxMaxActive = 1024, 1, 120, 500, 6
	}
	if s.SandboxMode == "" {
		s.SandboxMode = SandboxModeAuto
	}
	return s
}

// How sandboxes run. One setting covers both "where do commands run" and
// "how isolated are they", because they are the same decision.
const (
	SandboxModeAuto  = "auto"  // containers (gVisor when installed)
	SandboxModeRunsc = "runsc" // containers under gVisor
	SandboxModeRunc  = "runc"  // plain containers
	// SandboxModeNative: no containers. Commands run on the host under a
	// dedicated account (a remote computer), with every command and the
	// network of that machine; the file tools keep working on the sandbox
	// directories, which the host sees under NativeDataDir.
	SandboxModeNative = "native"
)

// ValidSandboxMode reports whether m is one of the four modes.
func ValidSandboxMode(m string) bool {
	switch m {
	case SandboxModeAuto, SandboxModeRunsc, SandboxModeRunc, SandboxModeNative:
		return true
	}
	return false
}

// Defaults are the settings before an admin changes anything.
func Defaults() core.ToolSettings {
	return sandboxDefaults(core.ToolSettings{
		SearchEnabled: true, SearchBackend: "searxng", SearchMaxResults: 8,
		FetchEnabled: true, FetchMaxChars: 12000,
		AllowedDomains: []string{}, BlockedDomains: []string{}, BlockedSearchTerms: []string{},
	})
}

// New loads the configuration, creating the defaults (with the bundled
// SearXNG as the search backend) on first start.
func New(ctx context.Context, st Store, box *secret.Box, searxngURL, fetcherURL string, sources tools.SourceStore, log *slog.Logger) (*Manager, error) {
	m := &Manager{st: st, box: box, log: log, fetcherURL: fetcherURL, sources: sources}
	var s core.ToolSettings
	switch err := st.GetSetting(ctx, keySettings, &s); {
	case errors.Is(err, store.ErrNotFound):
		s = Defaults()
		if err := st.PutSetting(ctx, keySettings, s); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	}
	var bs []stored
	switch err := st.GetSetting(ctx, keyBackends, &bs); {
	case errors.Is(err, store.ErrNotFound):
		bs = []stored{{SearchBackend: core.SearchBackend{ID: "searxng", Name: "SearXNG（内置）", Kind: core.SearchSearxng, BaseURL: searxngURL}}}
		if err := st.PutSetting(ctx, keyBackends, bs); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	}
	m.load(s, bs)
	return m, nil
}

func (m *Manager) load(s core.ToolSettings, bs []stored) {
	keys := map[string]string{}
	for i := range bs {
		b := &bs[i]
		b.HasKey = false
		if len(b.KeyEnc) == 0 {
			continue
		}
		key, err := m.box.Open(b.KeyEnc, "search:"+b.ID)
		if err != nil {
			m.log.Error("cannot decrypt search backend key; re-enter it on the tools page", "backend", b.ID, "err", err)
			continue
		}
		keys[b.ID], b.HasKey = key, true
	}
	s = sandboxDefaults(s)
	if s.AllowedDomains == nil {
		s.AllowedDomains = []string{}
	}
	if s.BlockedDomains == nil {
		s.BlockedDomains = []string{}
	}
	if s.BlockedSearchTerms == nil {
		s.BlockedSearchTerms = []string{}
	}
	m.mu.Lock()
	m.settings, m.backends, m.keys = s, bs, keys
	m.mu.Unlock()
}

func (m *Manager) Settings() core.ToolSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.settings
	s.AllowedDomains = slices.Clone(s.AllowedDomains)
	s.BlockedDomains = slices.Clone(s.BlockedDomains)
	s.BlockedSearchTerms = slices.Clone(s.BlockedSearchTerms)
	return s
}

// Backends returns the backends without keys.
func (m *Manager) Backends() []core.SearchBackend {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]core.SearchBackend, 0, len(m.backends))
	for _, b := range m.backends {
		v := b.SearchBackend
		v.Headers = maps(v.Headers)
		out = append(out, v)
	}
	return out
}

func maps(h map[string]string) map[string]string {
	out := make(map[string]string, len(h))
	for k, v := range h {
		out[k] = v
	}
	return out
}

func (m *Manager) backend(id string) (core.SearchBackend, string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, b := range m.backends {
		if b.ID == id {
			return b.SearchBackend, m.keys[id], true
		}
	}
	return core.SearchBackend{}, "", false
}

// NeedsKey reports whether a backend kind cannot work without an API key.
func NeedsKey(k core.SearchBackendKind) bool {
	return k == core.SearchTavily || k == core.SearchBrave || k == core.SearchSerper
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// ---- settings ----

func normalizeDomains(list []string) ([]string, error) {
	out := []string{}
	for _, raw := range list {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		d := tools.NormalizeDomain(raw)
		if d == "" {
			return nil, invalid("%q 不是有效的域名", strings.TrimSpace(raw))
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out, nil
}

// normalizeBlocked is normalizeDomains for the blocked list, whose entries
// may name a part of a site ("github.com/someorg").
func normalizeBlocked(list []string) ([]string, error) {
	out := []string{}
	for _, raw := range list {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		d := tools.NormalizeBlocked(raw)
		if d == "" {
			return nil, invalid("%q 不是有效的域名或网址", strings.TrimSpace(raw))
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out, nil
}

// normalizeTerms trims the blocked search terms and drops empty and repeated
// ones (ignoring case).
func normalizeTerms(list []string) ([]string, error) {
	out := []string{}
	for _, raw := range list {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if len([]rune(t)) > 100 {
			return nil, invalid("屏蔽的搜索词太长：%q", t)
		}
		if !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, t) }) {
			out = append(out, t)
		}
	}
	if len(out) > 500 {
		return nil, invalid("屏蔽的搜索词最多 500 个")
	}
	return out, nil
}

func (m *Manager) SaveSettings(ctx context.Context, s core.ToolSettings) (core.ToolSettings, error) {
	var err error
	switch {
	case s.SearchMaxResults < 1 || s.SearchMaxResults > 20:
		return s, invalid("每次搜索返回的结果数应在 1 到 20 之间")
	case s.FetchMaxChars < 1000 || s.FetchMaxChars > 100000:
		return s, invalid("网页正文字数上限应在 1000 到 100000 之间")
	case s.MaxCallsPerRun < 0 || s.MaxCallsPerRun > 2000:
		return s, invalid("每次任务的调用次数上限应在 0（不限）到 2000 之间")
	case s.SandboxMemoryMB < 256 || s.SandboxMemoryMB > 8192:
		return s, invalid("沙箱内存应在 256 到 8192 MB 之间")
	case s.SandboxCPUs < 1 || s.SandboxCPUs > 4:
		return s, invalid("沙箱 CPU 应在 1 到 4 个之间")
	case s.SandboxTimeoutSec < 5 || s.SandboxTimeoutSec > 1800:
		return s, invalid("单条命令的时间上限应在 5 到 1800 秒之间")
	case s.SandboxDiskMB != 0 && (s.SandboxDiskMB < 50 || s.SandboxDiskMB > 10240):
		return s, invalid("存储空间应在 50 到 10240 MB 之间，填 0 表示不限")
	case s.SandboxMaxActive < 1 || s.SandboxMaxActive > 64:
		return s, invalid("同时运行的沙箱数应在 1 到 64 之间")
	case !ValidSandboxMode(s.SandboxMode):
		return s, invalid("沙箱运行方式只能是 auto、runsc 或 runc")
	}
	s.SearchBackend = strings.TrimSpace(s.SearchBackend)
	if s.SearchEnabled {
		if _, _, ok := m.backend(s.SearchBackend); !ok {
			return s, invalid("请选择一个默认搜索后端")
		}
	}
	if s.AllowedDomains, err = normalizeDomains(s.AllowedDomains); err != nil {
		return s, err
	}
	if s.BlockedDomains, err = normalizeBlocked(s.BlockedDomains); err != nil {
		return s, err
	}
	if s.BlockedSearchTerms, err = normalizeTerms(s.BlockedSearchTerms); err != nil {
		return s, err
	}
	if err := m.st.PutSetting(ctx, keySettings, s); err != nil {
		return s, err
	}
	m.mu.Lock()
	m.settings = s
	m.mu.Unlock()
	return m.Settings(), nil
}

// ---- backends ----

// KeyAction says what to do with the stored API key on save.
type KeyAction string

const (
	KeyKeep  KeyAction = "keep"
	KeySet   KeyAction = "set"
	KeyClear KeyAction = "clear"
)

var (
	idPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	headerName = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	pathChars  = regexp.MustCompile(`^[A-Za-z0-9_.\-]*$`)
)

func validateBackend(b *core.SearchBackend) error {
	b.ID, b.Name = strings.TrimSpace(b.ID), strings.TrimSpace(b.Name)
	b.BaseURL = strings.TrimSpace(b.BaseURL)
	if b.Kind != core.SearchCustom {
		b.BaseURL = strings.TrimRight(b.BaseURL, "/")
	}
	switch {
	case b.PricePerCall < 0 || b.PricePerCall > 100:
		return invalid("每次调用的价格无效")
	case !idPattern.MatchString(b.ID):
		return invalid("ID 只能包含小写字母、数字和 -，且不超过 40 个字符")
	case b.Name == "":
		return invalid("名称不能为空")
	}
	switch b.Kind {
	case core.SearchSearxng, core.SearchCustom:
		if b.BaseURL == "" {
			return invalid("请填写 URL")
		}
	case core.SearchTavily, core.SearchBrave, core.SearchSerper:
	default:
		return invalid("不支持的后端类型 %q", b.Kind)
	}
	if b.BaseURL != "" && !strings.HasPrefix(b.BaseURL, "https://") && !strings.HasPrefix(b.BaseURL, "http://") {
		return invalid("URL 需以 http:// 或 https:// 开头")
	}
	if b.Kind != core.SearchCustom {
		// Presets define the request and response mapping themselves.
		b.Method, b.BodyTemplate, b.Headers = "", "", map[string]string{}
		b.ResultsPath, b.TitleField, b.URLField, b.SnippetField, b.DateField = "", "", "", "", ""
		return nil
	}
	b.Method = strings.ToUpper(strings.TrimSpace(b.Method))
	if b.Method == "" {
		b.Method = http.MethodGet
	}
	if b.Method != http.MethodGet && b.Method != http.MethodPost {
		return invalid("请求方法只能是 GET 或 POST")
	}
	if !strings.Contains(b.BaseURL, "{query}") && !strings.Contains(b.BodyTemplate, "{query}") {
		return invalid("URL 模板或请求体里需要包含 {query}")
	}
	if b.Method == http.MethodGet {
		b.BodyTemplate = ""
	}
	clean := map[string]string{}
	for k, v := range b.Headers {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if !headerName.MatchString(k) {
			return invalid("请求头名称 %q 无效", k)
		}
		clean[k] = strings.TrimSpace(v)
	}
	b.Headers = clean
	for _, p := range []*string{&b.ResultsPath, &b.TitleField, &b.URLField, &b.SnippetField, &b.DateField} {
		*p = strings.TrimSpace(*p)
		if !pathChars.MatchString(*p) {
			return invalid("字段路径 %q 无效（用 . 分隔，例如 data.items）", *p)
		}
	}
	if b.URLField == "" {
		return invalid("请填写结果里链接所在的字段")
	}
	return nil
}

type BackendInput struct {
	Backend   core.SearchBackend
	KeyAction KeyAction
	APIKey    string
}

// SaveBackend creates or updates a backend and returns its public view.
func (m *Manager) SaveBackend(ctx context.Context, in BackendInput, create bool) (core.SearchBackend, error) {
	b := in.Backend
	if err := validateBackend(&b); err != nil {
		return b, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	idx := slices.IndexFunc(m.backends, func(x stored) bool { return x.ID == b.ID })
	switch {
	case create && idx >= 0:
		return b, invalid("ID %q 已存在", b.ID)
	case !create && idx < 0:
		return b, ErrNotFound
	}
	rec := stored{SearchBackend: b}
	if idx >= 0 {
		rec.KeyEnc, rec.KeyHint = m.backends[idx].KeyEnc, m.backends[idx].KeyHint
	}
	key := m.keys[b.ID]
	switch in.KeyAction {
	case KeySet:
		key = strings.TrimSpace(in.APIKey)
		if key == "" {
			return b, invalid("API Key 不能为空")
		}
		enc, err := m.box.Seal(key, "search:"+b.ID)
		if err != nil {
			return b, err
		}
		rec.KeyEnc, rec.KeyHint = enc, secret.Hint(key)
	case KeyClear:
		key, rec.KeyEnc, rec.KeyHint = "", nil, ""
	}
	rec.HasKey = len(rec.KeyEnc) > 0
	next := slices.Clone(m.backends)
	if idx >= 0 {
		next[idx] = rec
	} else {
		next = append(next, rec)
	}
	if err := m.st.PutSetting(ctx, keyBackends, next); err != nil {
		return b, err
	}
	m.backends = next
	if key != "" {
		m.keys[b.ID] = key
	} else {
		delete(m.keys, b.ID)
	}
	return rec.SearchBackend, nil
}

func (m *Manager) DeleteBackend(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	idx := slices.IndexFunc(m.backends, func(x stored) bool { return x.ID == id })
	if idx < 0 {
		return ErrNotFound
	}
	if m.settings.SearchBackend == id {
		return invalid("这是正在使用的搜索后端，请先在「联网工具」里换成其他后端")
	}
	next := slices.Delete(slices.Clone(m.backends), idx, idx+1)
	if err := m.st.PutSetting(ctx, keyBackends, next); err != nil {
		return err
	}
	m.backends = next
	delete(m.keys, id)
	return nil
}

// TestBackend runs one search with a saved backend.
func (m *Manager) TestBackend(ctx context.Context, id, query string) ([]tools.SearchResult, time.Duration, error) {
	b, key, ok := m.backend(id)
	if !ok {
		return nil, 0, ErrNotFound
	}
	if NeedsKey(b.Kind) && key == "" {
		return nil, 0, errors.New("还没有设置 API Key")
	}
	start := time.Now()
	res, err := tools.NewSearchBackend(b, key).Search(ctx, tools.SearchQuery{Query: query, MaxResults: m.Settings().SearchMaxResults})
	return res, time.Since(start), err
}

// ---- per-run tools ----

// Kit is what a run (or Commander conversation) gets from the tool
// settings: its research tools, which share one call budget, the
// snapshot it records, and a downloader for sandbox_download that applies
// the same domain rules (callers wrap it with the same budget).
type Kit struct {
	Tools      []tools.Tool
	Snapshot   *core.ToolSnapshot
	Budget     *tools.Budget
	Downloader *tools.Downloader
}

// Research builds a Kit from the current settings.
func (m *Manager) Research() (Kit, error) {
	s := m.Settings()
	snap := &core.ToolSnapshot{Settings: s}
	policy := tools.DomainPolicy{Allowed: s.AllowedDomains, Blocked: s.BlockedDomains, BlockedTerms: s.BlockedSearchTerms}
	var ts []tools.Tool
	if s.SearchEnabled {
		b, key, ok := m.backend(s.SearchBackend)
		if !ok {
			return Kit{}, fmt.Errorf("默认搜索后端 %q 不存在，请到「工具」页面重新选择", s.SearchBackend)
		}
		if NeedsKey(b.Kind) && key == "" {
			return Kit{}, fmt.Errorf("搜索后端「%s」还没有设置 API Key，请到「工具」页面设置", b.Name)
		}
		ts = append(ts, &tools.WebSearch{Backend: tools.NewSearchBackend(b, key), BackendID: b.ID, MaxResults: s.SearchMaxResults, Policy: policy})
		snap.Backend = &core.SearchBackendRef{ID: b.ID, Name: b.Name, Kind: b.Kind}
	}
	if s.FetchEnabled {
		f := tools.NewWebFetch(m.fetcherURL, m.sources)
		f.MaxChars, f.Policy = s.FetchMaxChars, policy
		ts = append(ts, f)
	}
	budget := tools.NewBudget(s.MaxCallsPerRun)
	return Kit{
		Tools: tools.WithBudget(budget, ts...), Snapshot: snap, Budget: budget,
		Downloader: tools.NewDownloader(m.fetcherURL, m.sources, policy),
	}, nil
}
