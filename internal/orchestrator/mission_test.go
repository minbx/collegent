package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
)

func twoTeams() []core.Team {
	a, b := *testTeam(2), *testTeam(2)
	b.ID, b.Name = "team-2", "蓝队"
	return []core.Team{a, b}
}

func runEvents(cs *chatStore, typ core.EventType) []core.Event {
	cs.memStore.mu.Lock()
	defer cs.memStore.mu.Unlock()
	var out []core.Event
	for _, ev := range cs.memStore.events {
		if ev.RunID != "" && ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func missionRuns(t *testing.T, cs *chatStore) (core.Mission, []core.Run) {
	t.Helper()
	ms := mission(cs, "mission-1")
	runs, _ := cs.ListMissionRuns(context.Background(), ms.ID)
	return ms, runs
}

func TestCollabMissionSharesBoardsAndMessages(t *testing.T) {
	cs, m := setupChat(t, twoTeams()...)
	cs.addConv("c")
	sayAndAwaitResult(t, cs, m, "c", "派红队和蓝队协作调研固态电池")
	ms, runs := missionRuns(t, cs)
	if ms.Mode != core.ModeCollab || len(runs) != 2 || ms.FinishedAt == nil {
		t.Fatalf("mission: %+v runs: %d", ms, len(runs))
	}
	if !strings.Contains(lastReply(cs, "c"), "任务完成") {
		t.Fatalf("the Commander should wait for the mission: %q", lastReply(cs, "c"))
	}
	handled := 0
	for _, ev := range runEvents(cs, core.EvMessageSent) {
		var p core.MessageSentPayload
		_ = json.Unmarshal(ev.Payload, &p)
		if p.FromHandle == "" {
			continue
		}
		if p.ToHandle == "" || p.FromLabel == "" || !strings.Contains(p.ToLabel, "·") {
			t.Errorf("cross-team message must carry handles and real names: %+v", p)
		}
		handled++
	}
	if handled == 0 {
		t.Fatal("members should have messaged other participants")
	}
	// Tool results agents saw name no team or person.
	for _, ev := range runEvents(cs, core.EvToolResult) {
		var p core.ToolResultPayload
		_ = json.Unmarshal(ev.Payload, &p)
		if p.Name != "mission_directory" && p.Name != "mission_boards" {
			continue
		}
		// (The task text itself names the teams; who wrote what must not.)
		for _, leak := range []string{"队员A", "队员B", "队长", "mock", "author"} {
			if strings.Contains(p.Content, leak) {
				t.Errorf("%s leaked %q: %s", p.Name, leak, p.Content)
			}
		}
		if p.Name == "mission_boards" && !strings.Contains(p.Content, "板") {
			t.Errorf("boards: %s", p.Content)
		}
	}
}

func TestSplitMissionGivesEachTeamItsPart(t *testing.T) {
	cs, m := setupChat(t, twoTeams()...)
	cs.addConv("c")
	sayAndAwaitResult(t, cs, m, "c", "派红队和蓝队分工调研钠电池")
	ms, runs := missionRuns(t, cs)
	if ms.Mode != core.ModeSplit || len(runs) != 2 || runs[0].Prompt == runs[1].Prompt {
		t.Fatalf("each team gets its own part: %+v %+v", ms, runs)
	}
	if !strings.Contains(runs[0].Prompt, "第 1 部分") || !strings.Contains(runs[1].Prompt, "第 2 部分") {
		t.Fatalf("parts: %q / %q", runs[0].Prompt, runs[1].Prompt)
	}
}

func TestReviewMissionStages(t *testing.T) {
	cs, m := setupChat(t, twoTeams()...)
	cs.addConv("c")
	sayAndAwaitResult(t, cs, m, "c", "派红队调研固态电池，让蓝队挑错")
	ms, runs := missionRuns(t, cs)
	if ms.Mode != core.ModeReview || ms.FinishedAt == nil {
		t.Fatalf("mission: %+v", ms)
	}
	stages := map[string]string{}
	for _, r := range runs {
		stages[r.Stage] = r.TeamName
	}
	if stages[core.StageTarget] != "红队" || stages[core.StageReview] != "蓝队" || stages[core.StageResponse] != "红队" || len(runs) != 3 {
		t.Fatalf("stages: %v (%d runs)", stages, len(runs))
	}
	for _, r := range runs {
		switch r.Stage {
		case core.StageReview:
			if !strings.Contains(r.Prompt, "报告1（对应 板1）") {
				t.Errorf("the reviewers get the report by board number: %q", r.Prompt)
			}
		case core.StageResponse:
			if !strings.Contains(r.Prompt, "核查意见") {
				t.Errorf("the response run gets the challenges: %q", r.Prompt)
			}
		}
	}
	// The Commander gets the result only: the revised report. The tool is
	// called directly: the Commander itself no longer waits for the mission.
	res, err := m.waitForMission(context.Background(), m.state("c"), missionInput{MissionID: ms.ID})
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Results []struct {
			RunID string `json:"run_id"`
		} `json:"results"`
	}
	_ = json.Unmarshal([]byte(res), &out)
	if len(out.Results) != 1 {
		t.Fatalf("wait_for_mission should return only the revised report: %s", res)
	}
	for _, r := range runs {
		if r.ID == out.Results[0].RunID && r.Stage != core.StageResponse {
			t.Fatalf("result is not the response run: %s", res)
		}
	}
}
