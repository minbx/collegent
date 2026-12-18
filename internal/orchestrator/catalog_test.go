package orchestrator

import (
	"github.com/minbx/collegent/internal/config"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// The catalog must name every tool an agent can be given, and nothing else.
func TestCatalogCoversAllTools(t *testing.T) {
	st := newMemStore()
	r := newTestRunner(st, eventbus.New())
	tr := &teamRun{rs: &runState{r: r}}
	cm := &ChatManager{r: r}
	var all []tools.Tool
	all = append(all, webTools(st)...)
	all = append(all, tr.memberTools("member-1")...)
	all = append(all, tr.leaderTools()...)
	all = append(all, confidentialTool())
	r.onAsk = func(string) {}
	all = append(all, (&teamRun{rs: &runState{r: r, mission: core.Mission{ConversationID: "conv"}}}).askTool())
	all = append(all, cm.commanderTools("conv", &chatState{})...)
	all = append(all, r.ownTools(&runState{r: r, mission: core.Mission{UseKB: true}}, "researcher")...)
	r.sandbox = &fakeSandbox{}
	sbx := &runState{r: r, sandboxOn: true, mission: core.Mission{UseKB: true},
		kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{}, Downloader: &tools.Downloader{}, Budget: tools.NewBudget(0)}}
	all = append(all, r.sandboxTools(sbx, "member-1", sandbox.AccessMember)...)
	all = append(all, r.sandboxTools(sbx, "leader", sandbox.AccessNASRead)...)
	all = append(all, r.imageTools(sbx, seat{info: core.TeamAgent{ID: "member-1"}, model: config.Model{Vision: true}}, sandbox.AccessMember)...)
	fr := newFakeRemote()
	r.remote = fr
	sbx.remote = fr.comps
	all = append(all, r.remoteTools(sbx, "member-1")...)
	all = append(all, cm.remoteTools("conv", &chatState{})...)
	r.plugins = &fakePlugins{}
	all = append(all, cm.pluginTools("conv", &chatState{})...)
	lead := &teamRun{rs: &runState{r: r, id: "run-1"}, leader: seat{info: core.TeamAgent{ID: "leader"}}}
	h := &hub{r: r, mission: core.Mission{Mode: core.ModeCollab}}
	all = append(all, h.missionTools(lead, "leader")...)
	r.vault = newFakeVault()
	all = append(all, r.vaultTools(&runState{r: r, hasWallet: true}, "leader", true)...)
	all = append(all, cm.vaultTools("conv", &chatState{})...)
	r.layers = &fakeLayers{}
	all = append(all, cm.promptTools("conv", &chatState{})...)
	r.prompts = &fakeDefaults{}
	all = append(all, cm.defaultPromptTools("conv", &chatState{})...)
	r.files = &fakeSandbox{}
	all = append(all, cm.fileTools(&chatState{})...)
	all = append(all, cm.skillTools("conv", &chatState{})...)
	all = append(all, r.ownTools(&runState{r: r, skills: []store.ProjectSkill{{Name: "s"}}}, "researcher")...)

	want := map[string]bool{}
	for _, tl := range all {
		want[tl.Spec().Name] = true
	}
	got := map[string]bool{}
	for _, info := range Catalog() {
		if got[info.Name] {
			t.Errorf("catalog lists %s twice", info.Name)
		}
		got[info.Name] = true
		if !want[info.Name] {
			t.Errorf("catalog lists unknown tool %s", info.Name)
		}
	}
	for name := range want {
		if !got[name] {
			t.Errorf("catalog is missing tool %s", name)
		}
	}
}
