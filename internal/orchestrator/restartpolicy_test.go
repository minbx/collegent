package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store"
)

// restartStore adds to the chat test store what holding a run needs.
type restartStore struct {
	*chatStore
	rmu      sync.Mutex
	recent   []core.Event
	reasons  map[string]string
	reopened []string
}

func (s *restartStore) RecentRunEvents(context.Context, string, int) ([]core.Event, error) {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	return append([]core.Event(nil), s.recent...), nil
}

func (s *restartStore) SetRunPauseReason(_ context.Context, id, reason string) error {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	if s.reasons == nil {
		s.reasons = map[string]string{}
	}
	s.reasons[id] = reason
	return nil
}

func (s *restartStore) ReopenMission(_ context.Context, id string) error {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	s.reopened = append(s.reopened, id)
	return nil
}

// Like a washing machine or a 3D printer after a power cut: carry on by
// itself only when allowed, after a short outage, and when nothing with
// outside consequences may be half done.
func TestRestartPolicyDecidesWhetherARunCarriesOn(t *testing.T) {
	cs, m := setupChat(t)
	st := &restartStore{chatStore: cs}
	r := m.r
	r.store = st
	ctx := context.Background()
	mode, within := "auto", time.Hour
	r.restartPolicy = func() (string, time.Duration) { return mode, within }
	stoppedAgo := func(d time.Duration) {
		st.rmu.Lock()
		st.recent = []core.Event{
			{Type: core.EvToolResult, TS: time.Now().Add(-d)},
			{Type: core.EvRunFinished, TS: time.Now()}, // written by the start itself
		}
		st.rmu.Unlock()
	}
	transfer := map[string][]pendingOp{"member-1": {{Name: "wallet_transfer", Input: `{"amount":"5"}`, risky: true}}}

	stoppedAgo(5 * time.Minute)
	if got := r.holdReason(ctx, "run-1", nil); got != "" {
		t.Fatalf("auto, 5 minutes ago, nothing unsure: should carry on, got %q", got)
	}
	if got := r.holdReason(ctx, "run-1", transfer); !strings.Contains(got, "不知道做没做") || !strings.Contains(got, "wallet_transfer") {
		t.Fatalf("an unsure transfer holds the run whatever the setting: %q", got)
	}
	stoppedAgo(2 * time.Hour)
	if got := r.holdReason(ctx, "run-1", nil); !strings.Contains(got, "中断了约 2 小时，超过自动续跑的时限（1 小时）") {
		t.Fatalf("an outage longer than the window holds the run: %q", got)
	}
	mode = "ask"
	stoppedAgo(time.Minute)
	if got := r.holdReason(ctx, "run-1", nil); got != "设置为重启后先问你" {
		t.Fatalf("ask holds every run: %q", got)
	}
	mode = "off"
	if got := r.holdReason(ctx, "run-1", transfer); got != restartOff {
		t.Fatalf("off leaves the run failed: %q", got)
	}
}

// A held run is paused with the reason, its mission stays open, and its
// conversation is told without waking the Commander.
func TestHeldRunIsPausedAndItsConversationIsTold(t *testing.T) {
	cs, m := setupChat(t)
	st := &restartStore{chatStore: cs}
	m.r.store = st
	cs.addConv("cn")
	ctx := context.Background()
	ms, _ := cs.CreateMission(ctx, store.NewMission{Title: "部署网站", Label: "部署网站", Kind: "team"})
	cs.mu.Lock()
	cs.missions[ms.ID].ConversationID = "cn"
	cs.mu.Unlock()
	run, _ := cs.CreateRun(ctx, store.NewRun{Kind: core.RunTeam, TeamName: "运维组", MissionID: ms.ID})

	m.r.holdAfterRestart(ctx, run.ID, "设置为重启后先问你")

	cs.mu.Lock()
	fin := cs.finished[run.ID]
	cs.mu.Unlock()
	if fin.Status != core.RunPaused {
		t.Fatalf("held means paused: %+v", fin)
	}
	st.rmu.Lock()
	reason, reopened := st.reasons[run.ID], st.reopened
	st.rmu.Unlock()
	if !strings.HasPrefix(reason, restartHoldPrefix) || len(reopened) != 1 || reopened[0] != ms.ID {
		t.Fatalf("reason %q, reopened missions %v", reason, reopened)
	}
	waitFor(t, "the notice in the conversation", func() bool { return len(cs.convEvents("cn", core.EvChatUser)) == 1 })
	var p core.ChatUserPayload
	_ = json.Unmarshal(cs.convEvents("cn", core.EvChatUser)[0].Payload, &p)
	if !p.Notice || !strings.Contains(p.Text, "现在已暂停，等你确认后再继续") || !strings.Contains(p.Text, "设置为重启后先问你") {
		t.Fatalf("notice: %+v", p)
	}
	time.Sleep(200 * time.Millisecond)
	if n := len(cs.convEvents("cn", core.EvChatTurnFinished)); n != 0 {
		t.Fatalf("a held-run notice must not start a Commander reply, got %d", n)
	}
}
