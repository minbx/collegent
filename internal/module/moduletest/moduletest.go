// Package moduletest has test doubles of what the platform lends a module:
// a run, the file account, the team NAS and the HTTP helpers.
package moduletest

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/tools"
)

// Run is a run of team Team in project Project.
type Run struct {
	RunID, Project, Team string
	// Handles are the mission's participants; nil: the run is in none.
	Handles  map[string]module.Participant
	Snapshot *core.ToolSnapshot
	// Shared is the team NAS; nil: the run has none (and no sandbox).
	Shared     module.NAS
	Download   *tools.Downloader
	CallBudget *tools.Budget
	// KB: the mission lets its agents use the knowledge base.
	KB bool
	// Mates are the mission's other runs; nil: no mission done together.
	Mates []module.Peer
	// Answer is what AskPerson answers (nil: approved); Asked are the asks.
	Answer error
	Asked  []module.Action
	mu     sync.Mutex
	values map[any]any
}

func (r *Run) ID() string        { return r.RunID }
func (r *Run) ProjectID() string { return r.Project }
func (r *Run) TeamID() string    { return r.Team }

func (r *Run) Value(k any) any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.values[k]
}

func (r *Run) SetValue(k, v any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = map[any]any{}
	}
	r.values[k] = v
}

func (r *Run) Participant(_ context.Context, h string) (module.Participant, error) {
	if r.Handles == nil {
		return module.Participant{}, module.ErrNoMission
	}
	p, ok := r.Handles[strings.ToUpper(strings.TrimPrefix(h, "@"))]
	if !ok {
		return module.Participant{}, errors.New("no such handle: " + h)
	}
	return p, nil
}

func (r *Run) Tools() *core.ToolSnapshot     { return r.Snapshot }
func (r *Run) Sandbox() bool                 { return r.Shared != nil }
func (r *Run) Downloader() *tools.Downloader { return r.Download }
func (r *Run) Budget() *tools.Budget         { return r.CallBudget }
func (r *Run) KnowledgeBase() bool           { return r.KB }
func (r *Run) Peers() ([]module.Peer, bool)  { return r.Mates, r.Mates != nil }

func (r *Run) AskPerson(_ context.Context, _ string, a module.Action) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Asked = append(r.Asked, a)
	return r.Answer
}

func (r *Run) NAS() module.NAS {
	if r.Shared == nil {
		return nil
	}
	return r.Shared
}

// Files records what a module tells the platform about files and lets
// every write through unless Refuse is set.
type Files struct {
	Commands int // CommandRan calls
	mu       sync.Mutex
	Refuse   error
	Reads    []string                   // ns:path
	Writes   []string                   // ns:path
	Made     map[string]core.FileOrigin // origins set, by key
}

func (f *Files) Read(_ context.Context, ns, p string, _ module.Probe) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Reads = append(f.Reads, ns+":"+p)
}

func (f *Files) BeforeWrite(context.Context, string, string, module.Probe) error { return f.Refuse }

func (f *Files) Written(_ context.Context, ns, p string, _ module.Probe) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Writes = append(f.Writes, ns+":"+p)
}

func (f *Files) NASKey(p string, relative bool) (string, bool) {
	if !strings.HasPrefix(p, "/") {
		if !relative {
			return "", false
		}
		p = "/" + p
	}
	if !strings.HasPrefix(p, "/nas/") {
		return "", false
	}
	return strings.TrimPrefix(p, "/"), true
}

func (f *Files) GuardHandWrite(context.Context, string) error { return nil }

func (f *Files) SetOrigin(key, how, computer string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Made == nil {
		f.Made = map[string]core.FileOrigin{}
	}
	f.Made[key] = core.FileOrigin{Path: key, How: how, Computer: computer}
}

func (f *Files) Origins(context.Context) map[string]core.FileOrigin {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Made
}

func (f *Files) CommandRan(context.Context, time.Time, string) { f.Commands++ }

func (f *Files) HowMade(string) string { return module.MadeByCommand }

func (f *Files) OtherRuns(string) string { return "" }

// HTTP is module.HTTP with every request made by an admin whose password
// is "pw", in project p1.
type HTTP struct{}

func (HTTP) wrap(f module.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f(w, r, auth.User{ID: "u1", Username: "admin", Role: auth.RoleAdmin})
	}
}
func (k HTTP) Viewer(f module.Handler) http.HandlerFunc   { return k.wrap(f) }
func (k HTTP) Operator(f module.Handler) http.HandlerFunc { return k.wrap(f) }
func (k HTTP) Admin(f module.Handler) http.HandlerFunc    { return k.wrap(f) }
func (HTTP) Internal(w http.ResponseWriter, err error) {
	module.WriteErr(w, http.StatusInternalServerError, err.Error())
}
func (HTTP) ProjectFilter(http.ResponseWriter, *http.Request) (string, bool) { return "p1", true }
func (HTTP) ProjectFor(_ http.ResponseWriter, _ *http.Request, id string) (string, bool) {
	return id, true
}
func (HTTP) ConfirmPassword(_ context.Context, _ auth.User, pw string) (bool, error) {
	return pw == "pw", nil
}

// NAS is a team NAS in memory: path (/nas/…) → content.
type NAS struct {
	mu    sync.Mutex
	Files map[string][]byte
}

func (n *NAS) Tree(context.Context) ([]module.NASFile, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []module.NASFile
	for p, b := range n.Files {
		out = append(out, module.NASFile{Path: strings.TrimPrefix(p, "/"), Size: int64(len(b))})
	}
	return out, nil
}

func (n *NAS) Raw(_ context.Context, p string, max int64) ([]byte, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	b, ok := n.Files["/"+strings.TrimPrefix(p, "/")]
	if !ok {
		return nil, errors.New("no such file")
	}
	if int64(len(b)) > max {
		b = b[:max]
	}
	return b, nil
}

func (n *NAS) Read(_ context.Context, _, p string, max int) (string, []byte, error) {
	b, err := n.Raw(context.Background(), p, int64(max))
	return p, b, err
}

func (n *NAS) Write(_ context.Context, _, p string, data []byte) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.Files == nil {
		n.Files = map[string][]byte{}
	}
	n.Files[p] = append([]byte(nil), data...)
	return p, nil
}

func (n *NAS) Delete(_ context.Context, _, p string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.Files, p)
	return nil
}

// Gate is the Commander's gate. Pass approves (as "admin", approval ap-1)
// unless Refuse is set: then every action that waits for the user (Always,
// or not Explicit) is declined with it. FindTeam finds Teams by ID or name;
// without Teams, ref is team t-<ref>.
type Gate struct {
	Teams  []core.Team
	Refuse string
	UserID string
	Asked  []module.Action
	Done_  []string // "approval:failure" per Done, "approval>run,run" per Started
}

func (g *Gate) Pass(_ context.Context, a module.Action) (module.Approval, error) {
	g.Asked = append(g.Asked, a)
	if g.Refuse != "" && (a.Always || !a.Explicit) {
		return module.Approval{}, module.NotApproved{Msg: g.Refuse}
	}
	return module.Approval{ID: "ap-1", By: "admin"}, nil
}

func (g *Gate) Done(a module.Approval, failure string) { g.Done_ = append(g.Done_, a.ID+":"+failure) }

func (g *Gate) Started(a module.Approval, runIDs ...string) {
	g.Done_ = append(g.Done_, a.ID+">"+strings.Join(runIDs, ","))
}

func (g *Gate) User() string { return g.UserID }

func (g *Gate) FindTeam(_ context.Context, ref string) (core.Team, error) {
	if g.Teams == nil {
		return core.Team{ID: "t-" + ref, Name: ref}, nil
	}
	for _, t := range g.Teams {
		if t.ID == ref || t.Name == ref {
			return t, nil
		}
	}
	return core.Team{}, errors.New("unknown team " + ref)
}
