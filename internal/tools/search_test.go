package tools

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
)

func TestDomainPolicy(t *testing.T) {
	p := DomainPolicy{Allowed: []string{"example.com", "gov.cn"}, Blocked: []string{"bad.example.com"}}
	cases := map[string]bool{
		"https://example.com/a":         true,
		"https://www.example.com/a":     true,
		"https://bad.example.com/x":     false,
		"https://x.bad.example.com/x":   false,
		"https://notexample.com/":       false,
		"https://www.gov.cn/zhengce/":   true,
		"https://example.com.evil.net/": false,
		"not a url":                     false,
	}
	for u, ok := range cases {
		if got := p.Check(u) == ""; got != ok {
			t.Errorf("Check(%q) allowed=%v, want %v", u, got, ok)
		}
	}
	if (DomainPolicy{}).Check("anything") != "" {
		t.Error("empty policy must allow everything")
	}
	for in, want := range map[string]string{
		"https://WWW.Example.com/path?q=1": "www.example.com",
		"*.example.org":                    "example.org",
		"example.net:8443":                 "example.net",
		"no-dot":                           "",
		"a b.com":                          "",
	} {
		if got := NormalizeDomain(in); got != want {
			t.Errorf("NormalizeDomain(%q) = %q, want %q", in, got, want)
		}
	}
}

// A blocked entry with a path blocks only that part of a site: a replayed
// CTF's event repositories, not all of GitHub. Searches with a blocked term
// are refused before they reach the backend.
func TestBlockedPathsAndTerms(t *testing.T) {
	p := DomainPolicy{Blocked: []string{NormalizeBlocked("https://GitHub.com/DownUnderCTF/"), NormalizeBlocked("raw.githubusercontent.com/downunderctf")},
		BlockedTerms: []string{"writeup"}}
	cases := map[string]bool{
		"https://github.com/DownUnderCTF/Challenges_2025_Public":                          false,
		"https://github.com/downunderctf":                                                 false,
		"https://raw.githubusercontent.com/DownUnderCTF/Challenges_2024_Public/main/x.md": false,
		"https://github.com/DownUnderCTFX/other":                                          true,
		"https://github.com/pwntools/pwntools":                                            true,
		"https://raw.githubusercontent.com/pwntools/pwntools/dev/README.md":               true,
	}
	for u, ok := range cases {
		if got := p.Check(u) == ""; got != ok {
			t.Errorf("Check(%q) allowed=%v, want %v", u, got, ok)
		}
	}
	if NormalizeBlocked("https://Example.com:8443/A/b/?x=1") != "example.com/a/b" || NormalizeBlocked("no-dot/x") != "" {
		t.Errorf("NormalizeBlocked: %q %q", NormalizeBlocked("https://Example.com:8443/A/b/?x=1"), NormalizeBlocked("no-dot/x"))
	}
	if p.CheckQuery("DUCTF Love GranniE WriteUp") == "" || p.CheckQuery("pwntools rop tutorial") != "" {
		t.Error("CheckQuery")
	}
	called := false
	s := &WebSearch{Backend: searchFunc(func(context.Context, SearchQuery) ([]SearchResult, error) { called = true; return nil, nil }), Policy: p}
	if _, err := s.Call(context.Background(), Env{}, json.RawMessage(`{"query":"ductf 2025 osint writeup"}`)); err == nil || called {
		t.Fatalf("a blocked search must be refused before the backend: err=%v called=%v", err, called)
	}
}

func TestBudgetIsShared(t *testing.T) {
	a, b := NewFunc("a", "", func(context.Context, Env, struct{}) (string, error) { return "ok", nil }),
		NewFunc("b", "", func(context.Context, Env, struct{}) (string, error) { return "ok", nil })
	ts := WithBudget(NewBudget(3), a, b)
	var errs int
	for i := 0; i < 5; i++ {
		if _, err := ts[i%2].Call(context.Background(), Env{}, json.RawMessage(`{}`)); err != nil {
			errs++
		}
	}
	if errs != 2 {
		t.Fatalf("got %d refused calls, want 2 (budget 3 of 5 calls)", errs)
	}
	if got := WithBudget(NewBudget(0), a); got[0] != a {
		t.Error("a zero budget must leave tools unwrapped")
	}
}

func TestPresetsParseResponses(t *testing.T) {
	type seen struct {
		method, path, query, body string
		header                    http.Header
	}
	var last seen
	responses := map[string]string{
		"/search":            `{"results":[{"title":"A","url":"https://a.example/1","content":"sa","publishedDate":"2026-01-01"},{"title":"dup","url":"https://a.example/1"},{"title":"B","url":"https://b.example/2","content":"sb"}]}`,
		"/res/v1/web/search": `{"web":{"results":[{"title":"Brave","url":"https://brave.example/","description":"d","page_age":"2026-02-02"}]}}`,
		"/tavily/search":     `{"results":[{"title":"T","url":"https://t.example/","content":"c","published_date":"2026-03-03"}]}`,
		"/serper/search":     `{"organic":[{"title":"S","link":"https://s.example/","snippet":"sn","date":"Mar 3, 2026"}]}`,
		"/custom/api":        `{"data":{"items":[{"meta":{"t":"C"},"href":"https://c.example/","n":42}]}}`,
		"/custom/array":      `[{"href":"https://arr.example/"}]`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		last = seen{r.Method, r.URL.Path, r.URL.RawQuery, string(body), r.Header.Clone()}
		resp, ok := responses[r.URL.Path]
		if !ok {
			http.Error(w, "nope", http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, resp)
	}))
	defer srv.Close()
	q := SearchQuery{Query: `量子 "计算"`, MaxResults: 5}
	ctx := context.Background()

	res, err := NewSearchBackend(core.SearchBackend{Kind: core.SearchSearxng, BaseURL: srv.URL + "/"}, "").Search(ctx, q)
	if err != nil || len(res) != 2 || res[0].Snippet != "sa" || res[0].Published != "2026-01-01" {
		t.Fatalf("searxng: %v %+v", err, res)
	}
	if !strings.Contains(last.query, "format=json") || !strings.Contains(last.query, "q=%E9%87%8F") {
		t.Errorf("searxng query = %s", last.query)
	}

	res, err = NewSearchBackend(core.SearchBackend{Kind: core.SearchBrave, BaseURL: srv.URL}, "brave-key").Search(ctx, q)
	if err != nil || len(res) != 1 || res[0].Snippet != "d" || last.header.Get("X-Subscription-Token") != "brave-key" || !strings.Contains(last.query, "count=5") {
		t.Fatalf("brave: %v %+v %v", err, res, last)
	}

	res, err = NewSearchBackend(core.SearchBackend{Kind: core.SearchTavily, BaseURL: srv.URL + "/tavily"}, "tv-key").Search(ctx, q)
	if err != nil || len(res) != 1 || last.method != http.MethodPost || last.header.Get("Authorization") != "Bearer tv-key" {
		t.Fatalf("tavily: %v %+v %v", err, res, last)
	}
	var tv struct {
		Query      string `json:"query"`
		MaxResults int    `json:"max_results"`
	}
	if err := json.Unmarshal([]byte(last.body), &tv); err != nil || tv.Query != q.Query || tv.MaxResults != 5 {
		t.Fatalf("tavily body %s: %v", last.body, err)
	}

	res, err = NewSearchBackend(core.SearchBackend{Kind: core.SearchSerper, BaseURL: srv.URL + "/serper"}, "sk").Search(ctx, q)
	if err != nil || len(res) != 1 || res[0].URL != "https://s.example/" || last.header.Get("X-API-KEY") != "sk" {
		t.Fatalf("serper: %v %+v", err, res)
	}

	custom := core.SearchBackend{Kind: core.SearchCustom, Method: "GET", BaseURL: srv.URL + "/custom/api?q={query}&n={max_results}&k={api_key}",
		Headers: map[string]string{"X-Key": "{api_key}"}, ResultsPath: "data.items", TitleField: "meta.t", URLField: "href", SnippetField: "n"}
	res, err = NewSearchBackend(custom, "a&b").Search(ctx, q)
	if err != nil || len(res) != 1 || res[0].Title != "C" || res[0].Snippet != "42" {
		t.Fatalf("custom: %v %+v", err, res)
	}
	if !strings.Contains(last.query, "k=a%26b") || last.header.Get("X-Key") != "a&b" {
		t.Errorf("custom placeholders: %s %v", last.query, last.header)
	}

	arr := core.SearchBackend{Kind: core.SearchCustom, BaseURL: srv.URL + "/custom/array?q={query}", URLField: "href"}
	if res, err = NewSearchBackend(arr, "").Search(ctx, q); err != nil || len(res) != 1 {
		t.Fatalf("top-level array: %v %+v", err, res)
	}

	bad := core.SearchBackend{Kind: core.SearchCustom, BaseURL: srv.URL + "/missing?q={query}&key={api_key}", URLField: "u"}
	_, err = NewSearchBackend(bad, "secret-key").Search(ctx, q)
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "secret-key") {
		t.Fatalf("error must report status without the key: %v", err)
	}
	wrongPath := custom
	wrongPath.ResultsPath = "data.nothing"
	if _, err = NewSearchBackend(wrongPath, "").Search(ctx, q); err == nil || !strings.Contains(err.Error(), "data.nothing") {
		t.Fatalf("wrong path error: %v", err)
	}
}

type fakeBackend struct{ results []SearchResult }

func (f fakeBackend) Search(_ context.Context, q SearchQuery) ([]SearchResult, error) {
	if len(f.results) > q.MaxResults {
		return f.results[:q.MaxResults], nil
	}
	return f.results, nil
}

func TestWebSearchLimitsFiltersAndAnnotates(t *testing.T) {
	var rs []SearchResult
	for _, u := range []string{"https://blocked.example/1", "https://ok.example/2", "https://ok.example/3", "https://ok.example/4"} {
		rs = append(rs, SearchResult{URL: u})
	}
	ws := &WebSearch{Backend: fakeBackend{rs}, BackendID: "b1", MaxResults: 2, Policy: DomainPolicy{Blocked: []string{"blocked.example"}}}
	ctx, meta := WithMeta(context.Background())
	out, err := ws.Call(ctx, Env{}, json.RawMessage(`{"query":"x","max_results":10}`))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Results []SearchResult `json:"results"`
		Note    string         `json:"note"`
	}
	_ = json.Unmarshal([]byte(out), &body)
	if len(body.Results) != 2 || body.Results[0].URL != "https://ok.example/2" || body.Note == "" {
		t.Fatalf("got %s", out)
	}
	if meta.Map()["backend"] != "b1" {
		t.Errorf("meta = %v", meta.Map())
	}
}

func TestSearxngAllEnginesFailed(t *testing.T) {
	body := `{"results":[],"unresponsive_engines":[["brave","Suspended: too many requests"],["duckduckgo","CAPTCHA"]]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) }))
	defer srv.Close()
	b := NewSearchBackend(core.SearchBackend{Kind: core.SearchSearxng, BaseURL: srv.URL}, "")
	_, err := b.Search(context.Background(), SearchQuery{Query: "x"})
	var su *SearchUnavailable
	if !errors.As(err, &su) || len(su.Engines) != 2 || !strings.Contains(err.Error(), "duckduckgo: CAPTCHA") || !strings.Contains(err.Error(), "不代表没有相关资料") {
		t.Fatalf("want SearchUnavailable, got %v", err)
	}
	// Some engines failing while others answered is a normal search.
	body = `{"results":[{"title":"A","url":"https://a.example/"}],"unresponsive_engines":[["brave","Suspended: too many requests"]]}`
	if res, err := b.Search(context.Background(), SearchQuery{Query: "x"}); err != nil || len(res) != 1 {
		t.Fatalf("partial failure: %v %+v", err, res)
	}
	// Nothing found with every engine answering is an empty result.
	body = `{"results":[],"unresponsive_engines":[]}`
	if res, err := b.Search(context.Background(), SearchQuery{Query: "x"}); err != nil || len(res) != 0 {
		t.Fatalf("empty: %v %+v", err, res)
	}
}

type searchFunc func(context.Context, SearchQuery) ([]SearchResult, error)

func (f searchFunc) Search(ctx context.Context, q SearchQuery) ([]SearchResult, error) {
	return f(ctx, q)
}
