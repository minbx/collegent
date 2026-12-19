// Package moduletest has test doubles of what the platform lends a module:
// a run, the file account, the team NAS and the HTTP helpers.
package moduletest

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"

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
	mu         sync.Mutex
	values     map[any]any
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

func (r *Run) NAS() module.NAS {
	if r.Shared == nil {
		return nil
	}
	return r.Shared
}

// Files records what a module tells the platform about files and lets
// every write through unless Refuse is set.
type Files struct {
	mu     sync.Mutex
	Refuse error
	Reads  []string                   // ns:path
	Writes []string                   // ns:path
	Made   map[string]core.FileOrigin // origins set, by key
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
