package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/secret"
	"github.com/minbx/collegent/internal/store"
)

type memStore map[string][]byte

func (m memStore) GetSetting(_ context.Context, k string, v any) error {
	b, ok := m[k]
	if !ok {
		return store.ErrNotFound
	}
	return json.Unmarshal(b, v)
}

func (m memStore) PutSetting(_ context.Context, k string, v any) error {
	b, err := json.Marshal(v)
	m[k] = b
	return err
}

type echoIn struct {
	Text string `json:"text" jsonschema:"what to echo"`
}

// fakePlugin is an MCP server with a read-only echo and a tool that changes
// something; it requires a bearer key and records the last X-Secret header.
func fakePlugin(t *testing.T) (*httptest.Server, *atomic.Value, *atomic.Int32) {
	t.Helper()
	var secretSeen atomic.Value
	var sessions atomic.Int32
	s := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, &mcp.ServerOptions{Instructions: "use echo first"})
	mcp.AddTool(s, &mcp.Tool{Name: "echo", Description: "Echo text.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, _ *mcp.CallToolRequest, in echoIn) (*mcp.CallToolResult, map[string]string, error) {
			return nil, map[string]string{"echo": in.Text}, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "launch", Description: "Changes the world."},
		func(_ context.Context, _ *mcp.CallToolRequest, in echoIn) (*mcp.CallToolResult, map[string]string, error) {
			if in.Text == "fail" {
				return nil, nil, errors.New("launch failed on purpose")
			}
			return nil, map[string]string{"launched": in.Text}, nil
		})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { sessions.Add(1); return s }, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		secretSeen.Store(r.Header.Get("X-Secret"))
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &secretSeen, &sessions
}

func ptr(s string) *string { return &s }

func newManager(t *testing.T) (*Manager, memStore) {
	t.Helper()
	box, err := secret.New("test-secret-test-secret-test-secret")
	if err != nil {
		t.Fatal(err)
	}
	st := memStore{}
	m, err := New(context.Background(), st, box, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m, st
}

func TestPluginLifecycle(t *testing.T) {
	srv, secretSeen, _ := fakePlugin(t)
	m, st := newManager(t)
	ctx := context.Background()

	if _, err := m.Save(ctx, core.Plugin{ID: "Bad ID", URL: srv.URL}, nil, true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad id: %v", err)
	}
	p, err := m.Save(ctx, core.Plugin{ID: "fake", Name: "Fake", URL: srv.URL, Enabled: true},
		HeaderChange{"authorization": ptr("Bearer k"), "X-Secret": ptr("s3cret")}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.HeaderNames, []string{"Authorization", "X-Secret"}) || p.Ready() {
		t.Fatalf("saved %+v", p)
	}
	if strings.Contains(string(st[keyPlugins]), "s3cret") {
		t.Fatal("header values must be stored sealed")
	}

	// check: tools listed with default policies from the server's hints
	p, err = m.Check(ctx, "fake")
	if err != nil {
		t.Fatal(err)
	}
	pol := map[string]core.PluginPolicy{}
	for _, tl := range p.Tools {
		pol[tl.Name] = tl.Policy
	}
	if pol["echo"] != core.PolicyAuto || pol["launch"] != core.PolicyApprove || p.Instructions != "use echo first" || !p.Ready() {
		t.Fatalf("checked %+v", p)
	}
	if secretSeen.Load() != "s3cret" {
		t.Fatalf("header not sent: %v", secretSeen.Load())
	}

	// a policy survives a re-check
	if _, err := m.SetPolicy(ctx, "fake", "launch", core.PolicyOff); err != nil {
		t.Fatal(err)
	}
	if p, _ = m.Check(ctx, "fake"); p.Tools[slices.IndexFunc(p.Tools, func(t core.PluginTool) bool { return t.Name == "launch" })].Policy != core.PolicyOff {
		t.Fatal("policy lost on re-check")
	}

	// calls
	res, err := m.Call(ctx, "fake", "echo", json.RawMessage(`{"text":"hi"}`))
	if err != nil || res.IsErr || !strings.Contains(res.Text, `"echo":"hi"`) {
		t.Fatalf("echo: %+v %v", res, err)
	}
	res, err = m.Call(ctx, "fake", "launch", json.RawMessage(`{"text":"fail"}`))
	if err != nil || !res.IsErr || !strings.Contains(res.Text, "on purpose") {
		t.Fatalf("tool error must come back as IsErr: %+v %v", res, err)
	}

	// grants: only ready plugins are given to a team
	if err := m.Grant(ctx, "team-1", "fake"); err != nil {
		t.Fatal(err)
	}
	if got := m.ForTeam("team-1"); len(got) != 1 {
		t.Fatalf("for team %v", got)
	}
	// changing a header keeps the others and asks for a new check
	p, err = m.Save(ctx, core.Plugin{ID: "fake", Name: "Fake", URL: srv.URL, Enabled: true}, HeaderChange{"X-Secret": ptr("new")}, false)
	if err != nil || p.Ready() || !slices.Equal(p.HeaderNames, []string{"Authorization", "X-Secret"}) {
		t.Fatalf("after header change %+v %v", p, err)
	}
	if len(m.ForTeam("team-1")) != 0 {
		t.Fatal("an unchecked plugin is not given to teams")
	}
	if _, err := m.Check(ctx, "fake"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Call(ctx, "fake", "echo", json.RawMessage(`{"text":"x"}`)); err != nil || secretSeen.Load() != "new" {
		t.Fatalf("new header not used: %v %v", err, secretSeen.Load())
	}
	// a plugin from a reloaded manager still opens its headers
	m2, err := New(ctx, st, m.box, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	if _, err := m2.Call(ctx, "fake", "echo", json.RawMessage(`{"text":"y"}`)); err != nil {
		t.Fatalf("reloaded manager: %v", err)
	}

	if err := m.Delete(ctx, "fake"); err != nil {
		t.Fatal(err)
	}
	if len(m.Grants()) != 0 || len(m.Plugins()) != 0 {
		t.Fatal("delete must drop the plugin and its grants")
	}
}

func TestCheckRecordsFailure(t *testing.T) {
	srv, _, _ := fakePlugin(t)
	m, _ := newManager(t)
	ctx := context.Background()
	if _, err := m.Save(ctx, core.Plugin{ID: "nokey", URL: srv.URL, Enabled: true}, nil, true); err != nil {
		t.Fatal(err)
	}
	p, err := m.Check(ctx, "nokey")
	if err == nil || p.CheckError == "" || p.Ready() {
		t.Fatalf("a refused connection must be recorded: %+v %v", p, err)
	}
}

// A session the server forgot (plugin restarted) is reconnected once.
func TestCallReconnects(t *testing.T) {
	srv, _, sessions := fakePlugin(t)
	m, _ := newManager(t)
	ctx := context.Background()
	if _, err := m.Save(ctx, core.Plugin{ID: "fake", URL: srv.URL, Enabled: true}, HeaderChange{"Authorization": ptr("Bearer k")}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Check(ctx, "fake"); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	s := m.sessions["fake"]
	m.mu.Unlock()
	_ = s.Close() // the session is gone, as after a plugin restart
	before := sessions.Load()
	if res, err := m.Call(ctx, "fake", "echo", json.RawMessage(`{"text":"again"}`)); err != nil || !strings.Contains(res.Text, "again") {
		t.Fatalf("call after a lost session: %+v %v", res, err)
	}
	if sessions.Load() <= before {
		t.Fatal("expected a new session")
	}
}

func TestResultFiles(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nrest")
	big := make([]byte, maxFileBytes+1)
	r := toResult(&mcp.CallToolResult{Content: []mcp.Content{
		&mcp.TextContent{Text: "two files"},
		&mcp.ImageContent{Data: png, MIMEType: "image/png"},
		&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "ctfd-file:///7/capture.pcap", MIMEType: "application/vnd.tcpdump.pcap", Blob: []byte{1, 2, 3}}},
		&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///notes.txt", Text: "plain"}},
		&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///huge.bin", Blob: big}},
	}})
	if len(r.Files) != 3 {
		t.Fatalf("files: %+v", r.Files)
	}
	if r.Files[0].Name != "image-2.png" || string(r.Files[0].Data) != string(png) {
		t.Fatalf("image: %+v", r.Files[0])
	}
	if r.Files[1].Name != "7/capture.pcap" || len(r.Files[1].Data) != 3 || r.Files[2].Name != "notes.txt" || string(r.Files[2].Data) != "plain" {
		t.Fatalf("resources: %+v", r.Files[1:])
	}
	if !strings.HasPrefix(r.Text, "two files") || !strings.Contains(r.Text, "huge.bin") {
		t.Fatalf("text must keep the text and name the file left out: %q", r.Text)
	}
}
