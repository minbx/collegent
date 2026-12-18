package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/provider"
)

type SearchQuery struct {
	Query      string
	MaxResults int
}

type SearchResult struct {
	Title     string `json:"title"`
	URL       string `json:"url"`
	Snippet   string `json:"snippet"`
	Published string `json:"published,omitempty"`
}

// SearchBackend is the pluggable search interface.
type SearchBackend interface {
	Search(ctx context.Context, q SearchQuery) ([]SearchResult, error)
}

// ---- web_search tool ----

type webSearchInput struct {
	Query      string `json:"query" jsonschema:"required,description=Search query. Use the language most likely to find good sources."`
	MaxResults int    `json:"max_results,omitempty" jsonschema:"description=Number of results (optional; the platform sets the default and the maximum)"`
}

type WebSearch struct {
	Backend   SearchBackend
	BackendID string // recorded with each call for statistics
	// MaxResults is the default and the cap per call (default 8).
	MaxResults int
	Policy     DomainPolicy
}

func (t *WebSearch) Spec() provider.ToolSpec {
	return provider.ToolSpec{
		Name:        "web_search",
		Description: "Search the web. Returns titles, URLs and snippets. Use web_fetch to read a page in full before relying on it.",
		Schema:      schemaOf[webSearchInput](),
	}
}

func (t *WebSearch) Call(ctx context.Context, _ Env, input json.RawMessage) (string, error) {
	var in webSearchInput
	if err := decode(input, &in); err != nil {
		return "", err
	}
	in.Query = strings.TrimSpace(in.Query)
	if in.Query == "" {
		return "", errors.New("query must not be empty")
	}
	if why := t.Policy.CheckQuery(in.Query); why != "" {
		return "", errors.New(why)
	}
	limit := t.MaxResults
	if limit <= 0 {
		limit = 8
	}
	if in.MaxResults <= 0 || in.MaxResults > limit {
		in.MaxResults = limit
	}
	if t.BackendID != "" {
		Annotate(ctx, "backend", t.BackendID)
	}
	ask := in.MaxResults
	filtering := len(t.Policy.Allowed)+len(t.Policy.Blocked) > 0
	if filtering {
		ask = min(ask*2, 20) // some results will be dropped
	}
	results, err := t.Backend.Search(ctx, SearchQuery{Query: in.Query, MaxResults: ask})
	if err != nil {
		return "", err
	}
	out := make([]SearchResult, 0, in.MaxResults)
	dropped := 0
	for _, r := range results {
		if filtering && t.Policy.Check(r.URL) != "" {
			dropped++
			continue
		}
		if len(out) < in.MaxResults {
			out = append(out, r)
		}
	}
	res := map[string]any{"query": in.Query, "results": out}
	if dropped > 0 {
		res["note"] = fmt.Sprintf("%d results from sites outside the platform's domain rules were removed", dropped)
	}
	return toJSON(res), nil
}

// ---- HTTP JSON search backends ----

// HTTPSearch calls a search API over HTTP and maps its JSON response.
// The built-in kinds (SearXNG, Tavily, Brave, Serper) are presets of it.
// Placeholders in URL, Body and Headers: {query}, {max_results}, {api_key}.
type HTTPSearch struct {
	Method  string
	URL     string
	Body    string
	Headers map[string]string
	APIKey  string
	// Dot paths into the response: the result array, then fields per item.
	ResultsPath, TitleField, URLField, SnippetField, DateField string
	// FailedPath: where a metasearch backend lists the engines that did
	// not answer ([[name, reason], …]). With no results and engines
	// listed there, the search failed; it did not find nothing.
	FailedPath string
	Client     *http.Client
}

// Preset returns the request/response mapping for a backend kind. For
// custom backends it uses the backend's own fields.
func Preset(b core.SearchBackend) HTTPSearch {
	base := strings.TrimRight(strings.TrimSpace(b.BaseURL), "/")
	or := func(s, def string) string {
		if s == "" {
			return def
		}
		return s
	}
	switch b.Kind {
	case core.SearchSearxng:
		return HTTPSearch{Method: http.MethodGet, URL: base + "/search?q={query}&format=json",
			ResultsPath: "results", TitleField: "title", URLField: "url", SnippetField: "content", DateField: "publishedDate",
			FailedPath: "unresponsive_engines"}
	case core.SearchTavily:
		return HTTPSearch{Method: http.MethodPost, URL: or(base, "https://api.tavily.com") + "/search",
			Headers:     map[string]string{"Authorization": "Bearer {api_key}"},
			Body:        `{"query": "{query}", "max_results": {max_results}}`,
			ResultsPath: "results", TitleField: "title", URLField: "url", SnippetField: "content", DateField: "published_date"}
	case core.SearchBrave:
		return HTTPSearch{Method: http.MethodGet, URL: or(base, "https://api.search.brave.com") + "/res/v1/web/search?q={query}&count={max_results}",
			Headers:     map[string]string{"X-Subscription-Token": "{api_key}", "Accept": "application/json"},
			ResultsPath: "web.results", TitleField: "title", URLField: "url", SnippetField: "description", DateField: "page_age"}
	case core.SearchSerper:
		return HTTPSearch{Method: http.MethodPost, URL: or(base, "https://google.serper.dev") + "/search",
			Headers:     map[string]string{"X-API-KEY": "{api_key}"},
			Body:        `{"q": "{query}", "num": {max_results}}`,
			ResultsPath: "organic", TitleField: "title", URLField: "link", SnippetField: "snippet", DateField: "date"}
	}
	return HTTPSearch{Method: or(strings.ToUpper(b.Method), http.MethodGet), URL: base, Body: b.BodyTemplate, Headers: b.Headers,
		ResultsPath: b.ResultsPath, TitleField: b.TitleField, URLField: or(b.URLField, "url"), SnippetField: b.SnippetField, DateField: b.DateField}
}

// NewSearchBackend builds a backend from its configuration and key.
func NewSearchBackend(b core.SearchBackend, apiKey string) *HTTPSearch {
	h := Preset(b)
	h.APIKey = apiKey
	h.Client = &http.Client{Timeout: 25 * time.Second}
	return &h
}

func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

func fill(tmpl string, q SearchQuery, key string, esc func(string) string) string {
	return strings.NewReplacer(
		"{query}", esc(q.Query),
		"{max_results}", strconv.Itoa(q.MaxResults),
		"{api_key}", esc(key),
	).Replace(tmpl)
}

func (h *HTTPSearch) Search(ctx context.Context, q SearchQuery) ([]SearchResult, error) {
	if q.MaxResults <= 0 {
		q.MaxResults = 8
	}
	var body io.Reader
	if h.Method == http.MethodPost && h.Body != "" {
		body = strings.NewReader(fill(h.Body, q, h.APIKey, jsonEscape))
	}
	req, err := http.NewRequestWithContext(ctx, h.Method, fill(h.URL, q, h.APIKey, url.QueryEscape), body)
	if err != nil {
		return nil, fmt.Errorf("search backend: %w", err)
	}
	req.Header.Set("User-Agent", provider.UserAgent)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range h.Headers {
		req.Header.Set(k, fill(v, q, h.APIKey, func(s string) string { return s }))
	}
	resp, err := h.Client.Do(req)
	if err != nil {
		// Do not echo the URL: it may contain the key.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return nil, fmt.Errorf("search backend unavailable: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("search backend: read: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		snippet := strings.TrimSpace(string(raw))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "…"
		}
		if h.APIKey != "" {
			snippet = strings.ReplaceAll(snippet, h.APIKey, "***")
		}
		return nil, fmt.Errorf("search backend returned HTTP %d: %s", resp.StatusCode, snippet)
	}
	return h.parse(raw, q.MaxResults)
}

func (h *HTTPSearch) parse(raw []byte, max int) ([]SearchResult, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, errors.New("search backend did not return JSON")
	}
	items, ok := lookup(doc, h.ResultsPath).([]any)
	if !ok {
		if h.ResultsPath == "" {
			return nil, errors.New("search backend response is not a JSON array; set the results path")
		}
		return nil, fmt.Errorf("search backend response has no array at %q", h.ResultsPath)
	}
	out := make([]SearchResult, 0, max)
	seen := map[string]bool{}
	for _, it := range items {
		u := str(lookup(it, h.URLField))
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		r := SearchResult{URL: u, Title: str(lookup(it, h.TitleField))}
		if h.SnippetField != "" {
			r.Snippet = str(lookup(it, h.SnippetField))
		}
		if h.DateField != "" {
			r.Published = str(lookup(it, h.DateField))
		}
		out = append(out, r)
		if len(out) == max {
			break
		}
	}
	if len(out) == 0 && h.FailedPath != "" {
		if failed, _ := lookup(doc, h.FailedPath).([]any); len(failed) > 0 {
			var why []string
			for _, f := range failed {
				if pair, ok := f.([]any); ok && len(pair) == 2 {
					why = append(why, str(pair[0])+": "+str(pair[1]))
				}
			}
			return nil, &SearchUnavailable{Engines: why}
		}
	}
	return out, nil
}

// SearchUnavailable: every engine behind a metasearch backend failed
// (rate limits, CAPTCHAs, timeouts). The search did not run; that is not
// the same as finding nothing.
type SearchUnavailable struct{ Engines []string }

func (e *SearchUnavailable) Error() string {
	return "搜索暂时不可用：背后的搜索引擎都没有应答（" + strings.Join(e.Engines, "；") + "）。" +
		"这不代表没有相关资料，只是这次没能搜。可以过一会儿换个说法再搜，或者直接 web_fetch 已知的网址；" +
		"不要拿不相关的网页凑数，查不到的内容在汇报里如实写明。"
}

// lookup follows a dot path ("web.results", "items.0.link") through
// decoded JSON; an empty path returns v itself.
func lookup(v any, path string) any {
	if path == "" {
		return v
	}
	for _, part := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case nil:
		return ""
	}
	return ""
}
