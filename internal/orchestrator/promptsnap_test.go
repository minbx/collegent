package orchestrator

// Prompt snapshots: what each kind of agent is given when its model session
// starts — the system prompt and every tool with its description and schema —
// for the solo researcher, a team's leader and member, the Commander and the
// auditor, with and without the optional features (sandbox, remote
// computers, wallets, plugins). Moving code around must not change a byte of
// it; a change that means to is regenerated with
//
//	go test ./internal/orchestrator -run TestPromptSnapshots -update-prompts
//
// and the diff of testdata/prompts is reviewed like code.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/audit/auditmod"
	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/dossier/dossiermod"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/kb/kbmod"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/plugins/pluginmod"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/remote/remotemod"
	"github.com/minbx/collegent/internal/skills/skillmod"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/vault/vaultmod"
	"github.com/minbx/collegent/internal/vault/vaulttest"
)

var updatePrompts = flag.Bool("update-prompts", false, "rewrite testdata/prompts from the current code")

// sessionLog records the configuration of every model session the runner
// opens, then hands the session to the offline mock model.
type sessionLog struct {
	mu   sync.Mutex
	cfgs []provider.SessionConfig
}

func (l *sessionLog) open(ep config.Endpoint, c provider.SessionConfig) (provider.Session, error) {
	l.mu.Lock()
	l.cfgs = append(l.cfgs, c)
	l.mu.Unlock()
	return provider.New(ep, c)
}

func (l *sessionLog) all() []provider.SessionConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]provider.SessionConfig(nil), l.cfgs...)
}

// volatile is what differs between two runs of the same code: clock times
// and dates the prompts mention.
var volatile = regexp.MustCompile(`\d{4}-\d{2}-\d{2}([ T]\d{2}:\d{2}(:\d{2})?)?|\d{4}年\d{1,2}月\d{1,2}日|\b\d{2}:\d{2}(:\d{2})?\b`)

func renderSession(c provider.SessionConfig) string {
	var b strings.Builder
	b.WriteString(c.System)
	b.WriteString("\n\n======== tools ========\n")
	for _, t := range c.Tools {
		schema, _ := json.MarshalIndent(t.Schema, "", "  ")
		fmt.Fprintf(&b, "\n## %s\n%s\n%s\n", t.Name, t.Description, schema)
	}
	return volatile.ReplaceAllString(b.String(), "<time>")
}

// byAgent names each recorded session after the agent it belongs to, from
// the agent.started events (which carry the same system prompt).
func byAgent(t *testing.T, st *memStore, cfgs []provider.SessionConfig) map[string]string {
	t.Helper()
	who := map[string]string{}
	st.mu.Lock()
	for _, ev := range st.events {
		if ev.Type != core.EvAgentStarted {
			continue
		}
		var p core.AgentStartedPayload
		_ = json.Unmarshal(ev.Payload, &p)
		if _, ok := who[p.System]; !ok {
			who[p.System] = p.Agent.ID
		}
	}
	st.mu.Unlock()
	out := map[string]string{}
	for _, c := range cfgs {
		id, ok := who[c.System]
		if !ok {
			t.Fatalf("a session no agent.started event accounts for: %.120q", c.System)
		}
		if _, seen := out[id]; !seen {
			out[id] = renderSession(c)
		}
	}
	return out
}

func snapRun(t *testing.T, o Options, req StartRequest) map[string]string {
	t.Helper()
	st := newMemStore()
	o.Store = st
	return snapRunOn(t, st, o, req)
}

// snapRunOn is snapRun on a given store (o.Store, over st).
func snapRunOn(t *testing.T, st *memStore, o Options, req StartRequest) map[string]string {
	t.Helper()
	if o.Modules == nil {
		o.Modules = module.MustRegistry(snapAudit(), snapKB()) // the vent and the knowledge base agents have always had
	}
	bus, log := eventbus.New(), &sessionLog{}
	o.Bus, o.Sessions = bus, log.open
	if o.Endpoints == nil {
		o.Endpoints = testEndpoints
	}
	if o.Tools == nil && o.BaseTools == nil {
		o.BaseTools = webTools(st)
	}
	r := New(o)
	done := make(chan bool)
	go func() { done <- waitFinished(t, bus) }()
	time.Sleep(10 * time.Millisecond)
	if _, err := r.Start(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	<-done
	r.Shutdown(5 * time.Second)
	return byAgent(t, st, log.all())
}

// pluginsFor grants one plugin, with a tool under each policy, to every team.
func snapPlugins() *fakePlugins {
	return &fakePlugins{plugins: []core.Plugin{{ID: "ctfd", Name: "CTFd", Description: "比赛平台", Enabled: true,
		Instructions: "先列题目再提交。",
		Tools: []core.PluginTool{
			{Name: "challenges", Description: "列出题目", Policy: core.PolicyAuto},
			{Name: "submit", Description: "提交 flag", Policy: core.PolicyApprove,
				Schema: map[string]any{"type": "object", "properties": map[string]any{"flag": map[string]any{"type": "string"}}}},
			{Name: "reset", Description: "重置", Policy: core.PolicyOff},
		}}}}
}

func snapRemote() *fakeRemote {
	fr := newFakeRemote()
	_ = fr.Grant(context.Background(), "team-1", "gpu")
	return fr
}

// snapDossier is the dossier module over a store without runs: the
// Commander's get_dossier; nothing recorded.
func snapDossier() *dossiermod.Module { return dossiermod.New(noRuns{}, nil) }

type noRuns struct{ dossiermod.Store }

func (noRuns) GetRun(context.Context, string) (core.Run, error) { return core.Run{}, store.ErrNotFound }

// snapAudit is the audit module over a store without runs: the vent and
// request_audit; no audit of the scenarios' runs.
func snapAudit() *auditmod.Module { return auditmod.New(noAuditRuns{}, nil) }

// snapKB is the knowledge base, never searched in the scenarios.
func snapKB() *kbmod.Module { return kbmod.New(nil, nil) }

type noAuditRuns struct{ auditmod.Store }

func (noAuditRuns) GetRun(context.Context, string) (core.Run, error) {
	return core.Run{}, store.ErrNotFound
}

// snapSkillMod is the skills module over a store without skills: the
// Commander's skill tools, nothing for runs.
func snapSkillMod() *skillmod.Module {
	return skillmod.New(&skillMemStore{memStore: newMemStore()}, nil, nil)
}

// snapModules are the feature modules, with fakes behind them.
func snapModules(fr *fakeRemote, fp *fakePlugins) *module.Registry {
	vaults := &vaulttest.Fake{Wallets: []core.Wallet{{ID: "w1", Name: "红队金库", TeamID: "team-1", Status: core.WalletActive,
		Address: "0x1111111111111111111111111111111111111111"}}}
	return module.MustRegistry(remotemod.New(fr, noTeams{}, nil), pluginmod.New(fp, noTeams{}), snapSkillMod(), vaultmod.New(vaults, nil), snapDossier(), snapAudit(), snapKB())
}

func TestPromptSnapshots(t *testing.T) {
	got := map[string]map[string]string{}
	snapFR := snapRemote()

	got["solo"] = snapRun(t, Options{}, StartRequest{Prompt: "固态电池进展", Endpoint: "mock", Model: "mock-researcher"})
	got["solo-sandbox"] = snapRun(t, onSandbox(Options{Tools: sandboxSource{}, Modules: module.MustRegistry(snapAudit(), snapKB())}, &fakeSandbox{}),
		StartRequest{Prompt: "固态电池进展", Endpoint: "mock", Model: "mock-researcher"})
	got["team"] = snapRun(t, Options{}, StartRequest{Prompt: "固态电池进展", Team: testTeam(1)})
	got["team-all"] = snapRun(t, onSandbox(Options{Tools: sandboxSource{}, Modules: snapModules(snapFR, snapPlugins())}, &fakeSandbox{}),
		StartRequest{Prompt: "固态电池进展", Team: testTeam(1)})
	for _, sc := range []struct {
		name string
		req  StartRequest
	}{
		{"solo-skills", StartRequest{Prompt: "固态电池进展", Endpoint: "mock", Model: "mock-researcher", ProjectID: "p1"}},
		{"team-skills", StartRequest{Prompt: "固态电池进展", Team: &core.Team{ID: "team-1", Name: "红队", ProjectID: "p1", Config: testTeam(1).Config}}},
	} {
		sst := &skillMemStore{memStore: newMemStore(), skills: snapSkills()}
		got[sc.name] = snapRunOn(t, sst.memStore, onSandbox(Options{Store: sst, Modules: module.MustRegistry(skillmod.New(sst, nil, nil), snapAudit(), snapKB()), Tools: sandboxSource{}}, &fakeSandbox{}), sc.req)
	}
	got["commander"] = snapCommander(t, Options{Modules: module.MustRegistry(snapSkillMod(), snapDossier(), snapAudit(), snapKB())})
	got["commander-all"] = snapCommander(t, onSandbox(Options{Tools: sandboxSource{}, Modules: snapModules(snapFR, snapPlugins())}, &fakeSandbox{}))
	got["auditor"] = snapAuditor(t)

	dir := filepath.Join("testdata", "prompts")
	if *updatePrompts {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	for scenario, agents := range got {
		if len(agents) == 0 {
			t.Errorf("%s: no session was recorded", scenario)
		}
		for agent, text := range agents {
			path := filepath.Join(dir, scenario, agent+".txt")
			if *updatePrompts {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
				continue
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Errorf("%s: %v (new agent? run with -update-prompts)", path, err)
				continue
			}
			if d := firstDiff(string(want), text); d != "" {
				t.Errorf("%s changed:\n%s", path, d)
			}
		}
	}
	mods := onSandbox(Options{Modules: snapModules(snapFR, snapPlugins())}, &fakeSandbox{}).Modules
	traits := toolTraits(got, newTraitTable(mods), (&Runner{mods: mods}).Catalog())
	tpath := filepath.Join(dir, "tool-traits.txt")
	if *updatePrompts {
		if err := os.WriteFile(tpath, []byte(traits), 0o644); err != nil {
			t.Fatal(err)
		}
	} else if want, err := os.ReadFile(tpath); err != nil {
		t.Error(err)
	} else if d := firstDiff(string(want), traits); d != "" {
		t.Errorf("%s changed:\n%s", tpath, d)
	}
	if !*updatePrompts {
		// An agent that no longer gets a session is a change too.
		files, _ := filepath.Glob(filepath.Join(dir, "*", "*.txt"))
		for _, f := range files {
			scenario, agent := filepath.Base(filepath.Dir(f)), strings.TrimSuffix(filepath.Base(f), ".txt")
			if _, ok := got[scenario][agent]; !ok {
				t.Errorf("%s: this agent was not started any more", f)
			}
		}
	}
}

func snapCommander(t *testing.T, o Options) map[string]string {
	t.Helper()
	cs, log := newChatStore(*testTeam(1)), &sessionLog{}
	o.Store, o.Bus, o.Endpoints, o.Sessions, o.BaseTools, o.RunTimeout = cs, eventbus.New(), testEndpoints, log.open, webTools(cs.memStore), time.Minute
	r := New(o)
	t.Cleanup(func() { r.Shutdown(5 * time.Second) })
	m := NewChatManager(r, cs, mockCommander)
	m.SetAdminCheck(func(context.Context, string) bool { return true })
	cs.addConv("c")
	say(t, cs, m, "c", "你好")
	cfgs := log.all()
	if len(cfgs) == 0 {
		return nil
	}
	return map[string]string{"commander": renderSession(cfgs[0])}
}

// snapAuditor starts an audit of a finished team run.
func snapAuditor(t *testing.T) map[string]string {
	t.Helper()
	cs, log := newChatStore(), &sessionLog{}
	st := &auditMemStore{chatStore: cs, setting: core.ProjectAuditor{Endpoint: "mock", Model: "mock-researcher"}}
	r, am := withAuditor(st, Options{Sessions: func(ep config.Endpoint, c provider.SessionConfig) (provider.Session, error) {
		log.mu.Lock()
		log.cfgs = append(log.cfgs, c)
		log.mu.Unlock()
		return &scriptSession{}, nil
	}})
	t.Cleanup(func() { r.Shutdown(5 * time.Second) })
	cfg := core.TeamConfig{Leader: core.AgentConfig{Name: "老陈", Model: "m1"}, Members: []core.AgentConfig{{Name: "静态分析", Model: "m2"}}}
	cs.cmu.Lock()
	cs.created["run-t"] = store.NewRun{Kind: core.RunTeam, TeamName: "链上审计组", Team: &cfg}
	cs.cmu.Unlock()
	cs.mu.Lock()
	cs.finished["run-t"] = core.RunFinishedPayload{Status: core.RunSucceeded}
	cs.report = &core.TeamReport{Summary: "完成"}
	cs.mu.Unlock()
	if _, err := am.StartAudit(context.Background(), auditmod.AuditRequest{TargetRunID: "run-t", Trigger: core.AuditManual, Reasons: []string{"队员报告过阻碍"}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the auditor's session", func() bool { return len(log.all()) > 0 })
	return map[string]string{"auditor": renderSession(log.all()[0])}
}

var toolHeading = regexp.MustCompile(`(?m)^## (\S+)$`)

// toolTraits is what the platform knows about each tool besides its spec:
// its line in the admin catalog, whether a resumed run may repeat it
// (read-only) or must hold for a person (risky), whether the progress
// snapshot skips it and how it words a call, and the reason an audit gives
// for a run that used it.
func toolTraits(got map[string]map[string]string, tr traitTable, all []core.ToolInfo) string {
	catalog := map[string]core.ToolInfo{}
	names := map[string]bool{}
	for _, c := range all {
		catalog[c.Name] = c
		names[c.Name] = true
	}
	for _, agents := range got {
		for _, text := range agents {
			for _, m := range toolHeading.FindAllStringSubmatch(text, -1) {
				names[m[1]] = true
			}
		}
	}
	var lines []string
	for name := range names {
		audit := tr.Audit(name) // the reason a call gives for an audit (auditmod's riskReasons)
		if audit == "" {
			audit = "-"
		}
		c := catalog[name]
		lines = append(lines, fmt.Sprintf("%s\tcatalog=%s:%s\treadonly=%v\trisky=%v\tquiet=%v\tprogress=%s\taudit=%s",
			name, c.Group, c.Description, tr.readOnly(name), tr.risky(name), progressQuiet(name), progressPhrase(progressAction{name: name, say: tr[name].Progress, kind: tr.kind(name)}), audit))
	}
	slices.Sort(lines)
	var cat []string
	for _, c := range all {
		cat = append(cat, c.Name)
	}
	return strings.Join(lines, "\n") + "\n\ncatalog order: " + strings.Join(cat, " ") + "\n"
}

// firstDiff shows where two texts part, with a few lines around it.
func firstDiff(want, got string) string {
	if want == got {
		return ""
	}
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < max(len(w), len(g)); i++ {
		var a, b string
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			return fmt.Sprintf("line %d\n- %s\n+ %s", i+1, a, b)
		}
	}
	return "lengths differ"
}
