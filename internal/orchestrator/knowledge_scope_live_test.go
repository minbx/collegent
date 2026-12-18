package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// Run against a disposable database: COLLEGENT_LIVE_DB=1 and DATABASE_URL.
// Only the Commander gets global KB search; run agents retain the existing
// project, team, personal and sharing rules. No model or sandbox is called.
func TestKBCommanderGlobalSearchLive(t *testing.T) {
	if os.Getenv("COLLEGENT_LIVE_DB") == "" {
		t.Skip("set COLLEGENT_LIVE_DB=1 and DATABASE_URL for a disposable database")
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Fatal("DATABASE_URL must be explicit for this live test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	var projectIDs []string
	t.Cleanup(func() {
		if len(projectIDs) == 0 {
			return
		}
		cleanupCtx, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		conn, err := pgx.Connect(cleanupCtx, dsn)
		if err != nil {
			t.Errorf("connect for fixture cleanup: %v", err)
			return
		}
		defer conn.Close(cleanupCtx)
		for _, table := range []string{"kb_access_log", "kb_entries", "conversations", "runs", "teams"} {
			if _, err := conn.Exec(cleanupCtx, "DELETE FROM "+table+" WHERE project_id = ANY($1::uuid[])", projectIDs); err != nil {
				t.Errorf("cleanup %s: %v", table, err)
			}
		}
		if _, err := conn.Exec(cleanupCtx, "DELETE FROM projects WHERE id = ANY($1::uuid[])", projectIDs); err != nil {
			t.Errorf("cleanup projects: %v", err)
		}
	})

	marker := fmt.Sprintf("kbglobalreview%d", time.Now().UnixNano())
	var projects [2]core.Project
	var teams [2]core.Team
	var runs [2]core.Run
	var entries [2][]store.KBRecord
	scopes := []store.KBScope{store.KBScopeProject, store.KBScopeTeam, store.KBScopeAgent, store.KBScopeCommander}
	insert := func(in store.NewKBEntry) store.KBRecord {
		t.Helper()
		rec, _, err := st.InsertEntry(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	for i := range projects {
		projects[i], err = st.CreateProject(ctx, fmt.Sprintf("%s-%d", marker, i), "global KB search fixture")
		if err != nil {
			t.Fatal(err)
		}
		projectIDs = append(projectIDs, projects[i].ID)
		teams[i], err = st.CreateTeam(ctx, projects[i].ID, "fixture-team", core.TeamConfig{})
		if err != nil {
			t.Fatal(err)
		}
		runs[i], err = st.CreateRun(ctx, store.NewRun{
			Kind: core.RunTeam, Endpoint: "mock", Model: "review", Prompt: "fixture",
			ProjectID: projects[i].ID, TeamID: teams[i].ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, scope := range scopes {
			in := store.NewKBEntry{
				ProjectID: projects[i].ID, Scope: scope, Kind: store.KBKindNote,
				Title: marker, Body: "fixture body " + marker, Searchable: true,
			}
			switch scope {
			case store.KBScopeTeam:
				in.TeamID = teams[i].ID
			case store.KBScopeAgent:
				in.TeamID, in.RunID, in.AgentID = teams[i].ID, runs[i].ID, "member-1"
			case store.KBScopeCommander:
				in.AgentID = "commander"
			}
			entries[i] = append(entries[i], insert(in))
		}
	}
	shared := insert(store.NewKBEntry{
		ProjectID: projects[1].ID, Scope: store.KBScopeProject, Kind: store.KBKindNote,
		Title: marker, Body: marker, Searchable: true,
	})
	if _, err := st.SetKBShared(ctx, shared.Ref, "", true); err != nil {
		t.Fatal(err)
	}
	// Another project's lesson nobody reviewed, one a person kept in its
	// project, and an unreviewed lesson of the Commander's own project.
	lesson := insert(store.NewKBEntry{
		ProjectID: projects[1].ID, Scope: store.KBScopeProject, Kind: store.KBKindLesson,
		Title: marker, Body: marker, Searchable: true,
	})
	keptLesson := insert(store.NewKBEntry{
		ProjectID: projects[1].ID, Scope: store.KBScopeProject, Kind: store.KBKindLesson,
		Title: marker, Body: marker + " kept", Searchable: true,
	})
	if _, err := st.MarkKBReviewed(ctx, keptLesson.Ref, ""); err != nil {
		t.Fatal(err)
	}
	ownLesson := insert(store.NewKBEntry{
		ProjectID: projects[0].ID, Scope: store.KBScopeProject, Kind: store.KBKindLesson,
		Title: marker, Body: marker + " own", Searchable: true,
	})
	// Global search must still exclude archived and non-searchable rows.
	insert(store.NewKBEntry{
		ProjectID: projects[1].ID, Scope: store.KBScopeProject, Kind: store.KBKindNote,
		Title: marker, Body: marker, Searchable: true, Status: store.KBStatusArchived,
	})
	insert(store.NewKBEntry{
		ProjectID: projects[1].ID, Scope: store.KBScopeProject, Kind: store.KBKindNote,
		Title: marker, Body: marker, Searchable: false,
	})
	insert(store.NewKBEntry{
		ProjectID: projects[1].ID, Scope: store.KBScopeCommander, Kind: store.KBKindConvSummary,
		AgentID: "commander", Title: marker, Body: marker, Searchable: false,
	})
	conversation, err := st.CreateConversation(ctx, projects[0].ID, marker, "", "mock", "review")
	if err != nil {
		t.Fatal(err)
	}
	r := New(Options{Store: st, Bus: eventbus.New(), Endpoints: testEndpoints, RunTimeout: time.Minute})
	commander := kbCommander(conversation.ID, &chatState{project: projects[0].ID})
	member := kbCaller{
		rs: &runState{id: runs[0].ID, teamID: teams[0].ID,
			agentRoles: map[string]string{"member-1": "member", "member-2": "member", "leader": "leader"}},
		agentID: "member-1", project: func() string { return projects[0].ID },
	}
	call := func(t *testing.T, tool tools.Tool, in any, out any) {
		t.Helper()
		body, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		result, err := tool.Call(ctx, tools.Env{}, body)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(result), out); err != nil {
			t.Fatal(err)
		}
	}
	search := func(t *testing.T, caller kbCaller, kinds []string, scope string, want []string) {
		t.Helper()
		var out kbSearchOutput
		call(t, r.kbSearchTool(caller), kbSearchInput{Query: marker, Kinds: kinds, Scope: scope, Limit: 20}, &out)
		var refs []string
		for _, hit := range out.Results {
			refs = append(refs, hit.Ref)
			foreign := hit.Ref == shared.Ref || hit.Ref == lesson.Ref || hit.Ref == keptLesson.Ref
			for _, rec := range entries[1] {
				foreign = foreign || hit.Ref == rec.Ref
			}
			if foreign && hit.FromProject != projects[1].Name {
				t.Errorf("foreign hit %s has from_project=%q", hit.Ref, hit.FromProject)
			}
			if !foreign && hit.FromProject != "" {
				t.Errorf("own-project hit %s has from_project=%q", hit.Ref, hit.FromProject)
			}
		}
		slices.Sort(refs)
		want = slices.Clone(want)
		slices.Sort(want)
		if !slices.Equal(refs, want) {
			t.Fatalf("refs=%v, want %v", refs, want)
		}
	}
	notes := []string{"note", "conv_summary"}
	t.Run("commander_all_projects_all_scopes_only_searchable_active", func(t *testing.T) {
		want := []string{shared.Ref}
		for _, group := range entries {
			for _, rec := range group {
				want = append(want, rec.Ref)
			}
		}
		search(t, commander, notes, "", want)
	})
	// Another project's lesson stays out of the Commander's search until a
	// person has reviewed it; reviewed (here: kept in its project) it is found,
	// and an unreviewed lesson of its own project is found as before.
	t.Run("commander_default_skips_unreviewed_foreign_lesson", func(t *testing.T) {
		search(t, commander, nil, "", []string{keptLesson.Ref, ownLesson.Ref})
	})
	t.Run("commander_still_reads_unreviewed_foreign_lesson_by_ref", func(t *testing.T) {
		var out kbReadOutput
		call(t, r.kbReadTool(commander), kbReadInput{Ref: lesson.Ref}, &out)
		if out.Status != "active" || out.Text != marker {
			t.Fatalf("commander could not read the lesson by ref: %+v", out)
		}
	})
	// The candidate list is cut at a limit; the Commander's own project comes
	// first, so newer entries elsewhere cannot push it out.
	t.Run("own_project_first_under_the_limit", func(t *testing.T) {
		cands, err := st.ListKBSearchCandidates(ctx, projects[0].ID, []store.KBKind{store.KBKindNote},
			store.Principal{IsCommander: true}, len(entries[0]))
		if err != nil {
			t.Fatal(err)
		}
		var got, want []string
		for _, c := range cands {
			got = append(got, c.Ref)
		}
		for _, rec := range entries[0] {
			want = append(want, rec.Ref)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("limit %d kept %v, want the own project's %v", len(entries[0]), got, want)
		}
	})
	t.Run("commander_scope_filter_is_still_respected", func(t *testing.T) {
		search(t, commander, notes, "commander", []string{entries[0][3].Ref, entries[1][3].Ref})
	})
	t.Run("member_keeps_own_scopes_and_shared_foreign_entry", func(t *testing.T) {
		search(t, member, notes, "", []string{entries[0][0].Ref, entries[0][1].Ref, entries[0][2].Ref, shared.Ref})
	})
	t.Run("peer_cannot_find_teammates_personal_entry", func(t *testing.T) {
		peer := member
		peer.agentID = "member-2"
		search(t, peer, notes, "", []string{entries[0][0].Ref, entries[0][1].Ref, shared.Ref})
	})
	t.Run("leader_can_find_same_run_personal_entry", func(t *testing.T) {
		leader := member
		leader.agentID = "leader"
		search(t, leader, notes, "", []string{entries[0][0].Ref, entries[0][1].Ref, entries[0][2].Ref, shared.Ref})
	})
	t.Run("scope_input_cannot_grant_commander_access", func(t *testing.T) {
		search(t, member, notes, "commander", nil)
	})
	t.Run("ordinary_default_cannot_find_unshared_foreign_lesson", func(t *testing.T) {
		search(t, member, nil, "", []string{ownLesson.Ref})
	})
	t.Run("another_run_does_not_inherit_personal_entries", func(t *testing.T) {
		run, err := st.CreateRun(ctx, store.NewRun{
			Kind: core.RunTeam, Endpoint: "mock", Model: "review", Prompt: "fixture",
			ProjectID: projects[0].ID, TeamID: teams[0].ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		caller := member
		caller.rs = &runState{id: run.ID, teamID: teams[0].ID}
		search(t, caller, notes, "", []string{entries[0][0].Ref, entries[0][1].Ref, shared.Ref})
	})
	t.Run("another_team_in_project_only_gets_project_and_shared", func(t *testing.T) {
		team, err := st.CreateTeam(ctx, projects[0].ID, "other-team", core.TeamConfig{})
		if err != nil {
			t.Fatal(err)
		}
		run, err := st.CreateRun(ctx, store.NewRun{
			Kind: core.RunTeam, Endpoint: "mock", Model: "review", Prompt: "fixture",
			ProjectID: projects[0].ID, TeamID: team.ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		caller := member
		caller.rs = &runState{id: run.ID, teamID: team.ID}
		search(t, caller, notes, "", []string{entries[0][0].Ref, shared.Ref})
	})
	t.Run("global_read_retained_without_widening_ordinary_read", func(t *testing.T) {
		for _, rec := range entries[1] {
			var out kbReadOutput
			call(t, r.kbReadTool(commander), kbReadInput{Ref: rec.Ref}, &out)
			if out.Status != "active" || out.Text != rec.Body {
				t.Fatalf("commander could not read foreign %s: %+v", rec.Scope, out)
			}
			call(t, r.kbReadTool(member), kbReadInput{Ref: rec.Ref}, &out)
			if out.Status != "forbidden" || out.Text != "" {
				t.Fatalf("ordinary member read foreign %s: %+v", rec.Scope, out)
			}
		}
	})
}
