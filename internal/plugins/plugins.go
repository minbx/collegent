// Package plugins connects to MCP servers that add tools for agents.
//
// A plugin is an MCP server over Streamable HTTP (MCP spec 2025-06-18). The
// platform lists its tools (tools/list) and calls them (tools/call); it does
// not know what they do. An admin adds the server's URL and the headers it
// needs (stored sealed, like remote computers' keys), sets a policy per tool
// (auto, approve, off) and grants the plugin to teams. The spec asks that
// "there SHOULD always be a human in the loop with the ability to deny tool
// invocations" and that tool annotations be treated as untrusted: the policy,
// not the server's hints, decides what runs without a person.
package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	gomime "mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/secret"
	"github.com/minbx/collegent/internal/store"
)

var (
	ErrInvalid  = errors.New("invalid plugin")
	ErrNotFound = errors.New("plugin not found")
	ErrNotReady = errors.New("plugin is disabled or was never checked")
)

const (
	keyPlugins = "plugins"
	keyGrants  = "plugin_grants"
	// maxResult caps what one tool call hands back to an agent.
	maxResult = 30000
)

type Store interface {
	GetSetting(ctx context.Context, key string, v any) error
	PutSetting(ctx context.Context, key string, v any) error
}

type stored struct {
	core.Plugin
	HeadersEnc []byte `json:"headers_enc,omitempty"` // sealed JSON map of header -> value
}

type Manager struct {
	st  Store
	box *secret.Box
	log *slog.Logger

	mu       sync.Mutex
	plugins  []stored
	grants   map[string][]string // team ID -> plugin IDs
	sessions map[string]*mcp.ClientSession
}

func New(ctx context.Context, st Store, box *secret.Box, log *slog.Logger) (*Manager, error) {
	m := &Manager{st: st, box: box, log: log, grants: map[string][]string{}, sessions: map[string]*mcp.ClientSession{}}
	if err := st.GetSetting(ctx, keyPlugins, &m.plugins); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err := st.GetSetting(ctx, keyGrants, &m.grants); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if m.grants == nil {
		m.grants = map[string][]string{}
	}
	return m, nil
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

var (
	idPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,23}$`)
	headerPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

func (m *Manager) index(id string) int {
	return slices.IndexFunc(m.plugins, func(p stored) bool { return p.ID == id })
}

// Plugins lists them all (header values are never included).
func (m *Manager) Plugins() []core.Plugin {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]core.Plugin, 0, len(m.plugins))
	for _, p := range m.plugins {
		out = append(out, p.Plugin)
	}
	return out
}

func (m *Manager) Get(id string) (core.Plugin, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(id)
	if i < 0 {
		return core.Plugin{}, false
	}
	return m.plugins[i].Plugin, true
}

// HeaderChange sets (non-nil) or removes (nil) one header.
type HeaderChange map[string]*string

// Save creates or updates a plugin's settings. Headers not named keep their
// value. Tools and their policies are kept; Check refreshes them.
func (m *Manager) Save(ctx context.Context, in core.Plugin, headers HeaderChange, create bool) (core.Plugin, error) {
	in.ID = strings.TrimSpace(in.ID)
	in.Name = strings.TrimSpace(in.Name)
	in.URL = strings.TrimSpace(in.URL)
	in.Description = strings.TrimSpace(in.Description)
	if !idPattern.MatchString(in.ID) {
		return in, invalid("The ID may use only lowercase letters, digits and -, at most 24 characters")
	}
	if in.Name == "" {
		in.Name = in.ID
	}
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return in, invalid("The address must be http(s)://host/path, e.g. http://ctfd-plugin:8080/mcp")
	}
	if len([]rune(in.Description)) > 500 {
		return in, invalid("The description may be at most 500 characters")
	}
	for name, v := range headers {
		if !headerPattern.MatchString(name) {
			return in, invalid("Invalid header name %q", name)
		}
		if v != nil && strings.ContainsAny(*v, "\r\n") {
			return in, invalid("The value of header %s cannot contain a line break", name)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(in.ID)
	switch {
	case create && i >= 0:
		return in, invalid("ID %q already exists", in.ID)
	case !create && i < 0:
		return in, ErrNotFound
	}
	cur := map[string]string{}
	var rec stored
	if !create {
		rec = m.plugins[i]
		if cur, err = m.openHeaders(rec); err != nil {
			return in, err
		}
	}
	for name, v := range headers {
		name = http.CanonicalHeaderKey(name)
		if v == nil || *v == "" {
			delete(cur, name)
		} else {
			cur[name] = *v
		}
	}
	raw, _ := json.Marshal(cur)
	enc, err := m.box.Seal(string(raw), "plugin:"+in.ID)
	if err != nil {
		return in, err
	}
	names := make([]string, 0, len(cur))
	for k := range cur {
		names = append(names, k)
	}
	slices.Sort(names)
	urlChanged := create || rec.URL != in.URL
	p := in
	p.HeaderNames = names
	p.Tools, p.Instructions, p.CheckedAt, p.CheckError = rec.Tools, rec.Instructions, rec.CheckedAt, rec.CheckError
	if urlChanged || headers != nil && len(headers) > 0 {
		p.CheckedAt, p.CheckError = nil, "" // a new address or new credentials must be checked again
	}
	if p.Tools == nil {
		p.Tools = []core.PluginTool{}
	}
	next := slices.Clone(m.plugins)
	if create {
		next = append(next, stored{Plugin: p, HeadersEnc: enc})
	} else {
		next[i] = stored{Plugin: p, HeadersEnc: enc}
	}
	if err := m.st.PutSetting(ctx, keyPlugins, next); err != nil {
		return in, err
	}
	m.plugins = next
	m.dropSession(in.ID)
	return p, nil
}

func (m *Manager) openHeaders(rec stored) (map[string]string, error) {
	out := map[string]string{}
	if len(rec.HeadersEnc) == 0 {
		return out, nil
	}
	raw, err := m.box.Open(rec.HeadersEnc, "plugin:"+rec.ID)
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal([]byte(raw), &out)
}

func (m *Manager) Delete(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(id)
	if i < 0 {
		return ErrNotFound
	}
	next := slices.Delete(slices.Clone(m.plugins), i, i+1)
	grants := cloneGrants(m.grants)
	for team, ids := range grants {
		grants[team] = slices.DeleteFunc(ids, func(x string) bool { return x == id })
		if len(grants[team]) == 0 {
			delete(grants, team)
		}
	}
	if err := m.st.PutSetting(ctx, keyPlugins, next); err != nil {
		return err
	}
	if err := m.st.PutSetting(ctx, keyGrants, grants); err != nil {
		return err
	}
	m.plugins, m.grants = next, grants
	m.dropSession(id)
	return nil
}

// SetPolicy sets how agents may use one tool.
func (m *Manager) SetPolicy(ctx context.Context, id, tool string, p core.PluginPolicy) (core.Plugin, error) {
	switch p {
	case core.PolicyAuto, core.PolicyApprove, core.PolicyOff:
	default:
		return core.Plugin{}, invalid("The rule must be auto, approve or off")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(id)
	if i < 0 {
		return core.Plugin{}, ErrNotFound
	}
	next := slices.Clone(m.plugins)
	rec := next[i]
	rec.Tools = slices.Clone(rec.Tools)
	j := slices.IndexFunc(rec.Tools, func(t core.PluginTool) bool { return t.Name == tool })
	if j < 0 {
		return core.Plugin{}, invalid("The plugin has no tool %q", tool)
	}
	rec.Tools[j].Policy = p
	next[i] = rec
	if err := m.st.PutSetting(ctx, keyPlugins, next); err != nil {
		return core.Plugin{}, err
	}
	m.plugins = next
	return rec.Plugin, nil
}

// ---- grants ----

func (m *Manager) Grant(ctx context.Context, teamID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.index(id) < 0 {
		return ErrNotFound
	}
	if slices.Contains(m.grants[teamID], id) {
		return nil
	}
	grants := cloneGrants(m.grants)
	grants[teamID] = append(grants[teamID], id)
	if err := m.st.PutSetting(ctx, keyGrants, grants); err != nil {
		return err
	}
	m.grants = grants
	return nil
}

func (m *Manager) Revoke(ctx context.Context, teamID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	grants := cloneGrants(m.grants)
	grants[teamID] = slices.DeleteFunc(grants[teamID], func(x string) bool { return x == id })
	if len(grants[teamID]) == 0 {
		delete(grants, teamID)
	}
	if err := m.st.PutSetting(ctx, keyGrants, grants); err != nil {
		return err
	}
	m.grants = grants
	return nil
}

func cloneGrants(g map[string][]string) map[string][]string {
	out := make(map[string][]string, len(g))
	for k, v := range g {
		out[k] = slices.Clone(v)
	}
	return out
}

// Grants returns team ID -> plugin IDs.
func (m *Manager) Grants() map[string][]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneGrants(m.grants)
}

// ForTeam lists the ready plugins a team may use.
func (m *Manager) ForTeam(teamID string) []core.Plugin {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []core.Plugin
	for _, id := range m.grants[teamID] {
		if i := m.index(id); i >= 0 && m.plugins[i].Ready() {
			out = append(out, m.plugins[i].Plugin)
		}
	}
	return out
}

// ---- connections ----

type headerRT struct {
	h  map[string]string
	rt http.RoundTripper
}

func (t headerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range t.h {
		r.Header.Set(k, v)
	}
	return t.rt.RoundTrip(r)
}

func (m *Manager) dropSession(id string) {
	if s, ok := m.sessions[id]; ok {
		_ = s.Close()
		delete(m.sessions, id)
	}
}

// session returns a live MCP session to the plugin, connecting when needed.
func (m *Manager) session(ctx context.Context, id string) (*mcp.ClientSession, error) {
	m.mu.Lock()
	if s, ok := m.sessions[id]; ok {
		m.mu.Unlock()
		return s, nil
	}
	i := m.index(id)
	if i < 0 {
		m.mu.Unlock()
		return nil, ErrNotFound
	}
	rec := m.plugins[i]
	h, err := m.openHeaders(rec)
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	tr := &mcp.StreamableClientTransport{
		Endpoint:   rec.URL,
		HTTPClient: &http.Client{Transport: headerRT{h: h, rt: http.DefaultTransport}, Timeout: 5 * time.Minute},
		MaxRetries: 1,
		// One result carries the files of a call as base64 inside JSON: up
		// to maxFilesBytes, a third more once encoded. The SDK's default of
		// 16 MiB per event refused CTF attachments of 12 MB and more (run
		// 01a25085…adba: challenges 92 and 96 could not be downloaded).
		MaxEventSize: maxEventBytes,
	}
	cl := mcp.NewClient(&mcp.Implementation{Name: "collegent", Version: "1"}, nil)
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	s, err := cl.Connect(cctx, tr, nil)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.sessions[id]; ok { // another caller connected first
		_ = s.Close()
		return old, nil
	}
	m.sessions[id] = s
	return s, nil
}

// Check connects, lists the tools and stores them. A tool seen for the first
// time gets a default policy: auto when the server says it is read-only,
// approve otherwise; an admin changes it on the plugin page. Tools that
// disappeared are dropped; known tools keep their policy.
func (m *Manager) Check(ctx context.Context, id string) (core.Plugin, error) {
	m.mu.Lock()
	m.dropSession(id)
	m.mu.Unlock()
	listed, instr, cerr := m.list(ctx, id)
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(id)
	if i < 0 {
		return core.Plugin{}, ErrNotFound
	}
	next := slices.Clone(m.plugins)
	rec := next[i]
	rec.CheckedAt = &now
	if cerr != nil {
		rec.CheckError = cerr.Error()
	} else {
		rec.CheckError, rec.Instructions = "", strings.TrimSpace(instr)
		old := map[string]core.PluginPolicy{}
		for _, t := range rec.Tools {
			old[t.Name] = t.Policy
		}
		for k := range listed {
			if p, ok := old[listed[k].Name]; ok {
				listed[k].Policy = p
			} else if listed[k].ReadOnly {
				listed[k].Policy = core.PolicyAuto
			} else {
				listed[k].Policy = core.PolicyApprove
			}
		}
		rec.Tools = listed
	}
	next[i] = rec
	if err := m.st.PutSetting(ctx, keyPlugins, next); err != nil {
		return core.Plugin{}, err
	}
	m.plugins = next
	return rec.Plugin, cerr
}

func (m *Manager) list(ctx context.Context, id string) ([]core.PluginTool, string, error) {
	s, err := m.session(ctx, id)
	if err != nil {
		return nil, "", fmt.Errorf("连接失败：%w", err)
	}
	instr := ""
	if r := s.InitializeResult(); r != nil {
		instr = r.Instructions
	}
	out := []core.PluginTool{}
	for t, err := range s.Tools(ctx, nil) {
		if err != nil {
			return nil, "", fmt.Errorf("列出工具失败：%w", err)
		}
		schema := map[string]any{"type": "object", "properties": map[string]any{}}
		if t.InputSchema != nil {
			raw, _ := json.Marshal(t.InputSchema)
			var sm map[string]any
			if json.Unmarshal(raw, &sm) == nil && len(sm) > 0 {
				delete(sm, "$schema")
				schema = sm
			}
		}
		ro := t.Annotations != nil && t.Annotations.ReadOnlyHint
		out = append(out, core.PluginTool{Name: t.Name, Description: t.Description, Schema: schema, ReadOnly: ro})
	}
	return out, instr, nil
}

// Limits on the files one call may bring back (CTF attachments: pictures,
// archives, captures, binaries).
const (
	maxFileBytes  = 32 << 20
	maxFilesBytes = 64 << 20
	// maxEventBytes is what one server-sent event may hold: the files in
	// base64 and room for the rest of the result.
	maxEventBytes = maxFilesBytes/3*4 + 8<<20
)

// Call runs one tool. Result.IsErr is the tool's own error result (reported
// to the agent); err is a failure to reach the plugin. A dropped session is
// reconnected once.
func (m *Manager) Call(ctx context.Context, id, tool string, args json.RawMessage) (core.PluginResult, error) {
	var params map[string]any
	if len(args) > 0 && string(args) != "null" {
		if err := json.Unmarshal(args, &params); err != nil {
			return core.PluginResult{}, fmt.Errorf("arguments are not a JSON object: %w", err)
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		s, err := m.session(ctx, id)
		if err != nil {
			return core.PluginResult{}, err
		}
		r, err := s.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: params})
		if err != nil {
			if ctx.Err() != nil {
				return core.PluginResult{}, ctx.Err()
			}
			m.mu.Lock()
			m.dropSession(id)
			m.mu.Unlock()
			if attempt == 0 {
				continue
			}
			return core.PluginResult{}, err
		}
		return toResult(r), nil
	}
	return core.PluginResult{}, errors.New("unreachable")
}

// toResult keeps the text and collects the files: images, audio and
// embedded resources (a blob, or a text resource saved as a file).
func toResult(r *mcp.CallToolResult) core.PluginResult {
	var b strings.Builder
	var files []core.PluginFile
	var skipped []string
	total := 0
	add := func(name, mime string, data []byte) {
		if len(data) > maxFileBytes || total+len(data) > maxFilesBytes {
			skipped = append(skipped, fmt.Sprintf("%s（%d 字节）", name, len(data)))
			return
		}
		total += len(data)
		files = append(files, core.PluginFile{Name: name, MIMEType: mime, Data: data})
	}
	for i, c := range r.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			b.WriteString(c.Text)
		case *mcp.ImageContent:
			add(fmt.Sprintf("image-%d%s", i+1, extFor(c.MIMEType)), c.MIMEType, c.Data)
		case *mcp.AudioContent:
			add(fmt.Sprintf("audio-%d%s", i+1, extFor(c.MIMEType)), c.MIMEType, c.Data)
		case *mcp.EmbeddedResource:
			if c.Resource == nil {
				continue
			}
			name := resourceName(c.Resource.URI, i+1)
			data := c.Resource.Blob
			if data == nil {
				data = []byte(c.Resource.Text)
			}
			add(name, c.Resource.MIMEType, data)
		}
	}
	if b.Len() == 0 && r.StructuredContent != nil {
		raw, _ := json.Marshal(r.StructuredContent)
		b.Write(raw)
	}
	text := b.String()
	if rs := []rune(text); len(rs) > maxResult {
		text = string(rs[:maxResult]) + "\n…（插件返回的内容过长，已截断）"
	}
	if len(skipped) > 0 {
		text += fmt.Sprintf("\n（插件返回的文件太大，没有保存：%s；单个文件上限 %d MB，一次合计 %d MB）",
			strings.Join(skipped, "、"), maxFileBytes>>20, maxFilesBytes>>20)
	}
	return core.PluginResult{Text: text, IsErr: r.IsError, Files: files}
}

// resourceName is the file name a resource URI ends in (file:///a/b.png ->
// b.png), or resource-N when it has none.
func resourceName(uri string, n int) string {
	if u, err := url.Parse(uri); err == nil {
		p := u.Path
		if p == "" {
			p = u.Opaque
		}
		// Keep the last folder with the name: a plugin keeps files of different
		// things apart that way (CTFd: <challenge id>/<name>), so two
		// challenges' chall.zip do not overwrite each other in the NAS.
		var segs []string
		for _, s := range strings.Split(p, "/") {
			if s != "" && s != "." && s != ".." {
				segs = append(segs, s)
			}
		}
		if len(segs) > 2 {
			segs = segs[len(segs)-2:]
		}
		if len(segs) > 0 {
			return strings.Join(segs, "/")
		}
	}
	return fmt.Sprintf("resource-%d", n)
}

func extFor(mime string) string {
	if exts, _ := gomime.ExtensionsByType(mime); len(exts) > 0 {
		return exts[0]
	}
	return ""
}

// Close drops every session.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.sessions {
		m.dropSession(id)
	}
}
