package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/minbx/collegent/internal/provider"
)

// ---- domain policy ----

// DomainPolicy restricts which sites search results and fetches may point
// to. A domain matches itself and its subdomains; a blocked entry with a
// path ("github.com/someorg") blocks only that part of the site. Searches
// containing a blocked term are refused.
type DomainPolicy struct {
	Allowed      []string
	Blocked      []string
	BlockedTerms []string
}

// NormalizeBlocked is NormalizeDomain that keeps a path ("GitHub.com/Org/" ->
// "github.com/org"): a blocked entry may name a part of a site.
func NormalizeBlocked(s string) string {
	t := strings.ToLower(strings.TrimSpace(s))
	if i := strings.Index(t, "://"); i >= 0 {
		t = t[i+3:]
	}
	if i := strings.IndexAny(t, "?#"); i >= 0 {
		t = t[:i]
	}
	host, path, _ := strings.Cut(t, "/")
	host = NormalizeDomain(host)
	if host == "" {
		return ""
	}
	if path = strings.Trim(path, "/"); path != "" {
		return host + "/" + path
	}
	return host
}

// CheckQuery returns why a web search is refused, or "" if it may run.
func (p DomainPolicy) CheckQuery(q string) string {
	lq := strings.ToLower(q)
	for _, t := range p.BlockedTerms {
		if t != "" && strings.Contains(lq, strings.ToLower(t)) {
			return fmt.Sprintf("searches containing %q are blocked by the platform administrator", t)
		}
	}
	return ""
}

// NormalizeDomain turns user input ("https://www.Example.com/x", "*.example.com")
// into a bare lower-case host; it returns "" for input that is not a domain.
func NormalizeDomain(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	s = strings.TrimPrefix(s, "*.")
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, ":"); i >= 0 && !strings.Contains(s, "]") {
		s = s[:i]
	}
	s = strings.Trim(s, ".")
	if s == "" || strings.ContainsAny(s, " \t@") || !strings.Contains(s, ".") && s != "localhost" {
		return ""
	}
	return s
}

func matchDomain(host, domain string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

// Check returns why rawURL is not allowed, or "" if it is.
func (p DomainPolicy) Check(rawURL string) string {
	if len(p.Allowed) == 0 && len(p.Blocked) == 0 {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return "invalid URL"
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	path := strings.ToLower(strings.Trim(u.Path, "/"))
	for _, d := range p.Blocked {
		dh, dp, _ := strings.Cut(d, "/")
		if !matchDomain(host, dh) {
			continue
		}
		if dp == "" {
			return fmt.Sprintf("the domain %s is blocked by the platform administrator", host)
		}
		if path == dp || strings.HasPrefix(path, dp+"/") {
			return fmt.Sprintf("%s/%s is blocked by the platform administrator", host, dp)
		}
	}
	if len(p.Allowed) == 0 {
		return ""
	}
	for _, d := range p.Allowed {
		if matchDomain(host, d) {
			return ""
		}
	}
	return fmt.Sprintf("only these domains may be used: %s", strings.Join(p.Allowed, ", "))
}

// ---- per-run call budget ----

// Budget is a shared counter limiting research tool calls in one run.
type Budget struct {
	max  int64
	used atomic.Int64
}

func NewBudget(max int) *Budget { return &Budget{max: int64(max)} }

type budgeted struct {
	Tool
	b *Budget
}

// WithBudget wraps tools so that, together, they can be called at most
// b.max times; nil or a zero budget leaves them unlimited.
func WithBudget(b *Budget, ts ...Tool) []Tool {
	if b == nil || b.max <= 0 {
		return ts
	}
	out := make([]Tool, len(ts))
	for i, t := range ts {
		out[i] = budgeted{Tool: t, b: b}
	}
	return out
}

func (t budgeted) Call(ctx context.Context, env Env, input json.RawMessage) (string, error) {
	if n := t.b.used.Add(1); n > t.b.max {
		return "", fmt.Errorf("the web call budget for this run is used up (at most %d web_search/web_fetch calls in total); "+
			"stop searching and finish with the information you already have", t.b.max)
	}
	return t.Tool.Call(ctx, env, input)
}

func (t budgeted) Spec() provider.ToolSpec { return t.Tool.Spec() }

// ---- call annotations ----

type metaKey struct{}

// Meta collects details a tool reports about one call (e.g. the search
// backend used); they are stored with the tool.result event.
type Meta struct {
	mu     sync.Mutex
	m      map[string]string
	images []provider.Image
}

// ShowImage hands a picture to the model with the current tool's result.
func ShowImage(ctx context.Context, im provider.Image) bool {
	m, ok := ctx.Value(metaKey{}).(*Meta)
	if !ok {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.images = append(m.images, im)
	return true
}

// Images returns the pictures the tool showed.
func (m *Meta) Images() []provider.Image {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.images
}

func WithMeta(ctx context.Context) (context.Context, *Meta) {
	m := &Meta{}
	return context.WithValue(ctx, metaKey{}, m), m
}

// Annotate records a detail about the current tool call, if anyone listens.
func Annotate(ctx context.Context, key, value string) {
	m, ok := ctx.Value(metaKey{}).(*Meta)
	if !ok {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]string{}
	}
	m.m[key] = value
}

func (m *Meta) Map() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.m
}
