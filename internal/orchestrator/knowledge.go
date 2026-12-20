package orchestrator

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// teamMemberStore is the one write a team run needs at start-up; see
// recordTeamMembership.
type teamMemberStore interface {
	UpsertTeamMember(ctx context.Context, teamID, userID, role string) error
}

var _ teamMemberStore = (*store.Store)(nil)

type memoWriteInput struct {
	Content string `json:"content" jsonschema:"required,description=What you want to remember"`
}

// memos keeps each agent's private memos for one run.
type memos struct {
	mu sync.Mutex
	by map[string][]core.Memo
}

// ownTools are the per-agent tools every research agent gets: a private
// memo. The knowledge base (kbmod) comes right after.
func (r *Runner) ownTools(rs *runState, agentID string) []tools.Tool {
	ts := []tools.Tool{
		tools.NewFunc("memo_write",
			"Write a private memo to yourself (working notes, hunches, things to check). Nobody else on the team can read it; "+
				"post what the team should know on the whiteboard instead.",
			func(ctx context.Context, _ tools.Env, in memoWriteInput) (string, error) {
				content := strings.TrimSpace(in.Content)
				if content == "" {
					return "", errors.New("content must not be empty")
				}
				m, err := r.store.InsertMemo(ctx, core.Memo{RunID: rs.id, AgentID: agentID, Content: content})
				if err != nil {
					return "", err
				}
				rs.memos.mu.Lock()
				if rs.memos.by == nil {
					rs.memos.by = map[string][]core.Memo{}
				}
				rs.memos.by[agentID] = append(rs.memos.by[agentID], m)
				n := len(rs.memos.by[agentID])
				rs.memos.mu.Unlock()
				rs.emit(agentID, 0, core.EvMemoWritten, core.MemoWrittenPayload{Memo: m})
				return "已记下（你的第 " + strconv.Itoa(n) + " 条备忘）", nil
			}),
		tools.NewFunc("memo_read", "Read your own private memos from this run.",
			func(context.Context, tools.Env, struct{}) (string, error) {
				rs.memos.mu.Lock()
				defer rs.memos.mu.Unlock()
				out := []string{}
				for _, m := range rs.memos.by[agentID] {
					out = append(out, m.Content)
				}
				return tools.ToJSON(map[string]any{"memos": out}), nil
			}),
	}
	return ts
}
