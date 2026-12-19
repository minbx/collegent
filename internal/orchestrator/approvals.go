package orchestrator

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
)

// Approvals on the run page: an agent's action that waits for a person
// (a plugin tool under the approve policy).

// approvalWait is how long a request waits for a person.
const approvalWait = 30 * time.Minute

type runApproval struct {
	run   string
	ch    chan decision
	ev    core.ApprovalRequestedPayload
	agent string
	at    time.Time
}

type runApprovals struct {
	mu sync.Mutex
	m  map[string]*runApproval
}

// askPerson records the request on the run and waits for a decision, the
// run ending, or approvalWait (module.Run.AskPerson).
func (r *Runner) askPerson(ctx context.Context, rs *runState, agentID string, a module.Action) error {
	id := newID()
	ask := core.ApprovalRequestedPayload{ApprovalID: id, Action: a.Name, Title: a.Title, Detail: a.Detail, Reason: a.Reason, Initiative: true}
	ap := &runApproval{run: rs.id, ch: make(chan decision, 1), ev: ask, agent: agentID, at: time.Now()}
	r.approvals.mu.Lock()
	if r.approvals.m == nil {
		r.approvals.m = map[string]*runApproval{}
	}
	r.approvals.m[id] = ap
	r.approvals.mu.Unlock()
	defer func() {
		r.approvals.mu.Lock()
		delete(r.approvals.m, id)
		r.approvals.mu.Unlock()
	}()
	rs.emit(agentID, 0, core.EvApprovalRequested, ask)
	timer := time.NewTimer(approvalWait)
	defer timer.Stop()
	select {
	case d := <-ap.ch:
		rs.emit(agentID, 0, core.EvApprovalResolved, core.ApprovalResolvedPayload{ApprovalID: id, Approved: d.approved, Comment: d.comment, By: d.by, RunID: rs.id})
		if !d.approved {
			msg := "没有被批准"
			if d.comment != "" {
				msg += "：" + d.comment
			}
			return errors.New(msg + "。不要换个方式重试同一件事；需要的话向队长或用户说明。")
		}
		return nil
	case <-timer.C:
		rs.emit(agentID, 0, core.EvApprovalResolved, core.ApprovalResolvedPayload{ApprovalID: id, Expired: true, Comment: "超过 30 分钟没有人处理", RunID: rs.id})
		return errors.New("30 分钟内没有人批准，这次调用没有执行")
	case <-ctx.Done():
		rs.emit(agentID, 0, core.EvApprovalResolved, core.ApprovalResolvedPayload{ApprovalID: id, Expired: true, Comment: "执行已结束", RunID: rs.id})
		return ctx.Err()
	}
}

// ResolveApproval records a person's decision on a waiting request.
func (r *Runner) ResolveApproval(runID, approvalID string, approved bool, comment, by string) error {
	r.approvals.mu.Lock()
	ap, ok := r.approvals.m[approvalID]
	if ok && ap.run == runID {
		delete(r.approvals.m, approvalID) // the first decision is the only one
	}
	r.approvals.mu.Unlock()
	if !ok || ap.run != runID {
		return ErrNotFound
	}
	ap.ch <- decision{approved: approved, comment: strings.TrimSpace(comment), by: by}
	return nil
}

// PendingApprovals lists the requests waiting for a person, oldest first.
func (r *Runner) PendingApprovals() []core.PendingApproval {
	r.approvals.mu.Lock()
	defer r.approvals.mu.Unlock()
	out := []core.PendingApproval{}
	for _, ap := range r.approvals.m {
		out = append(out, core.PendingApproval{RunID: ap.run, Agent: ap.agent, Since: ap.at, Ask: ap.ev})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Since.Before(out[j].Since) })
	return out
}
