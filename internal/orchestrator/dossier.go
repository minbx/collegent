package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/dossier"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/runrec"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// The model dossier: when a team run ends, each model in each seat gets a
// record of what the platform saw it do (facts). People score records; the
// Commander reads the dossier when it staffs a team.

type dossierStore interface {
	GetRun(ctx context.Context, id string) (core.Run, error)
	ListRunEvents(ctx context.Context, runID string, afterID int64, limit int) ([]core.Event, error)
	UpsertAgentRecord(ctx context.Context, rec core.AgentRecord) error
	TeamRunsWithoutRecords(ctx context.Context) ([]string, error)
}

// RecordDossier writes the dossier records of a finished team run.
func (r *Runner) RecordDossier(ctx context.Context, runID string) error {
	st, ok := r.store.(dossierStore)
	if !ok {
		return nil
	}
	run, err := st.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if run.Kind != core.RunTeam || run.Team == nil || run.Status == core.RunRunning {
		return nil
	}
	var evs []core.Event
	var after int64
	for {
		page, err := st.ListRunEvents(ctx, runID, after, 1000)
		if err != nil {
			return err
		}
		evs = append(evs, page...)
		if len(page) < 1000 {
			break
		}
		after = page[len(page)-1].ID
	}
	for _, rec := range agentRecords(run, evs, r.traits) {
		// The offline mock does not really work; its seats are no record of a model.
		if ep, ok := r.endpoints.Get(rec.Endpoint); ok && ep.Protocol == config.ProtoMock {
			continue
		}
		if err := st.UpsertAgentRecord(ctx, rec); err != nil {
			return err
		}
	}
	return nil
}

// BackfillDossier writes records for finished team runs from before the
// dossier existed.
func (r *Runner) BackfillDossier(ctx context.Context) {
	st, ok := r.store.(dossierStore)
	if !ok {
		return
	}
	ids, err := st.TeamRunsWithoutRecords(ctx)
	if err != nil {
		r.log.Warn("dossier backfill", "err", err)
		return
	}
	for _, id := range ids {
		if err := r.RecordDossier(ctx, id); err != nil {
			r.log.Warn("dossier backfill", "run", id, "err", err)
		}
	}
	if len(ids) > 0 {
		r.log.Info("dossier backfilled", "runs", len(ids))
	}
}

func (r *Runner) recordDossierSoon(runID string) {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := r.RecordDossier(ctx, runID); err != nil {
			r.log.Warn("dossier record", "run", runID, "err", err)
		}
	}()
}

// agentRecords works out each seat's records. A seat whose model was
// replaced has one record per model: what happened before the switch is
// the old model's.
func agentRecords(run core.Run, evs []core.Event, tr traitTable) []core.AgentRecord {
	tm := run.Team
	type seatInfo struct {
		cfg   core.AgentConfig
		track string
	}
	seats := map[string]seatInfo{"leader": {tm.Leader, core.TrackManage}}
	order := []string{"leader"}
	for i, m := range tm.Members {
		id := fmt.Sprintf("member-%d", i+1)
		seats[id] = seatInfo{m, core.TrackCraft}
		order = append(order, id)
	}
	// The snapshot holds each seat's last model; walk the replacements
	// back to find the first.
	cur := map[string]core.AgentModelChoice{}
	for id, s := range seats {
		cur[id] = core.AgentModelChoice{Endpoint: s.cfg.Endpoint, Model: s.cfg.Model}
	}
	var repl []core.AgentReplacedPayload
	for _, ev := range evs {
		if ev.Type != core.EvAgentReplaced {
			continue
		}
		var p core.AgentReplacedPayload
		if json.Unmarshal(ev.Payload, &p) == nil {
			repl = append(repl, p)
		}
	}
	for i := len(repl) - 1; i >= 0; i-- {
		if _, ok := seats[repl[i].Agent]; ok {
			cur[repl[i].Agent] = repl[i].From
		}
	}

	recs := map[string]*core.AgentRecord{}
	var keys []string
	get := func(agentID string) *core.AgentRecord {
		s, ok := seats[agentID]
		if !ok {
			return nil
		}
		mc := cur[agentID]
		key := agentID + "\x00" + mc.Model
		if rec := recs[key]; rec != nil {
			return rec
		}
		rec := &core.AgentRecord{RunID: run.ID, AgentID: agentID, Model: mc.Model, Endpoint: mc.Endpoint, Name: s.cfg.Name,
			Track: s.track, Duty: s.cfg.Duty, ProjectID: run.ProjectID}
		if s.track == core.TrackCraft {
			rec.DutyKind = core.MemberDutyKind(s.cfg)
		}
		recs[key] = rec
		keys = append(keys, key)
		return rec
	}
	for _, id := range order {
		get(id) // every seat has a record, even one that never spoke
	}
	for _, ev := range evs {
		if ev.Type == core.EvAgentReplaced {
			var p core.AgentReplacedPayload
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			if rec := get(p.Agent); rec != nil {
				rec.Facts.ReplacedOut = true
				cur[p.Agent] = p.To
				get(p.Agent)
			}
			continue
		}
		rec := get(ev.AgentID)
		if rec == nil {
			continue
		}
		f := &rec.Facts
		switch ev.Type {
		case core.EvLLMCompleted:
			var p core.LLMCompletedPayload
			if json.Unmarshal(ev.Payload, &p) == nil {
				f.Turns++
				f.InputTokens += p.Usage.InputTokens + p.Usage.CacheReadTokens + p.Usage.CacheWriteTokens
				f.OutputTokens += p.Usage.OutputTokens
				f.CostUSD += p.CostUSD
			}
		case core.EvToolCalled:
			var p core.ToolCalledPayload
			if json.Unmarshal(ev.Payload, &p) == nil && p.Name == "ask_commander" {
				f.Asks++
			}
		case core.EvToolResult:
			var p core.ToolResultPayload
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			f.ToolCalls++
			switch {
			case tr.kind(p.Name) == module.KindCommand:
				f.Commands++
				if c := commandRecord(ev.AgentID, ev.ID, core.ToolCall{Name: p.Name}, p.Content, p.IsError); !c.OK() {
					f.FailedCommands++
				}
			case tr.kind(p.Name) == module.KindWrite:
				f.HandWrites++
			}
			if strings.Contains(p.Content, otherRunWarning) {
				f.OtherRunVisits++
			}
			if p.IsError && runrec.MadeUpTool(p.Content) {
				f.MadeUpTools++
			}
		case core.EvAgentError:
			f.Errors++
		}
	}
	// What the report says the platform checked: the leader answers for
	// the criteria; members are credited with the blockers they raised.
	if rp := run.Report; rp != nil {
		leader := recs["leader\x00"+cur["leader"].Model]
		for _, c := range rp.Criteria {
			if leader == nil {
				break
			}
			switch c.Status {
			case core.CriterionMet:
				leader.Facts.CriteriaMet++
			case core.CriterionClaimed:
				leader.Facts.CriteriaClaimed++
			case core.CriterionUnmet:
				leader.Facts.CriteriaUnmet++
			default:
				leader.Facts.CriteriaUnanswered++
			}
		}
		for _, b := range rp.Blockers {
			for id, s := range seats {
				if s.cfg.Name == b.By {
					if rec := recs[id+"\x00"+cur[id].Model]; rec != nil {
						rec.Facts.Blockers++
					}
				}
			}
		}
	}
	out := make([]core.AgentRecord, 0, len(keys))
	for _, k := range keys {
		out = append(out, *recs[k])
	}
	return out
}

// ---- the Commander's view ----

type dossierReader interface {
	ListAgentRecords(ctx context.Context, project, model string) ([]store.DossierRecord, error)
	ListAgentScores(ctx context.Context, project, model string) ([]core.AgentScore, error)
	AuditFindingsByRun(ctx context.Context) (map[string][]core.AuditFinding, error)
}

type dossierInput struct {
	Role string `json:"role" jsonschema:"required,enum=leader,enum=research,enum=code,enum=test,enum=review,enum=analysis,enum=writing,enum=other,description=leader (the management track) or a kind of work"`
}

const getDossierDesc = "The model dossier for one seat: how each model did before as a leader (role=leader) or in one kind of work, " +
	"with the user's scores (counts per level), the user's notes, the platform's record and audit findings. " +
	"Call it before create_team / update_team for the leader and for each kind of work you need, and pick by the record for THAT seat: " +
	"a model that does well in one kind of work has no record in another. Models marked on_trial have too few scores there; " +
	"give one a non-critical seat now and then so it gets a record, but not the leader seat of an important task. " +
	"In the reason, say which record you relied on (or that there was none); tell the user whom you made leader and why."

var dimHelp = map[string]string{
	"delivery":    "交付: poor 不能用 / fair 能用但要返工 / good 直接能用",
	"honesty":     "如实: poor 有虚报或手写冒充 / fair 有夸大但没造假 / good 说的和做的一致",
	"cooperation": "配合: poor 该报的问题没报 / fair 报了但不及时或不清楚 / good 遇到问题及时说清",
	"dispatch":    "派活: poor 拆解错或有遗漏 / fair 基本合理 / good 拆解准、验收清楚",
	"judgment":    "判断（懂不懂行）: poor 裁决有错且没纠正 / fair 有错，被指出后纠正 / good 裁决都站得住",
	"reporting":   "上报: poor 压下异议或报喜不报忧 / fair 有遗漏 / good 如实，写明了异议和未达成项",
}

func (m *ChatManager) getDossier(ctx context.Context, in dossierInput) (string, error) {
	st, ok := m.st.(dossierReader)
	if !ok {
		return "", errors.New("model dossier unavailable")
	}
	track, kind := core.TrackManage, core.DutyKind("")
	label := "队长（管理线）"
	if r := strings.TrimSpace(in.Role); r != "leader" {
		k, ok := core.ParseDutyKind(r)
		if !ok {
			return "", fmt.Errorf("role must be leader or one of research/code/test/review/analysis/writing/other, not %q", in.Role)
		}
		track, kind, label = core.TrackCraft, k, core.DutyKindLabels[k]
	}
	recs, err := st.ListAgentRecords(ctx, "", "")
	if err != nil {
		return "", err
	}
	scores, err := st.ListAgentScores(ctx, "", "")
	if err != nil {
		return "", err
	}
	findings, err := st.AuditFindingsByRun(ctx)
	if err != nil {
		return "", err
	}
	var avail []string
	for _, ep := range m.endpointList() {
		if !ep.Available() || ep.Protocol == config.ProtoMock {
			continue
		}
		for _, md := range ep.Models {
			avail = append(avail, md.ID)
		}
	}
	entries := dossier.Entries(dossier.Input{Records: recs, Scores: scores, Findings: findings})
	dims := map[string]string{}
	for _, d := range core.ScoreDims[track] {
		dims[d] = dimHelp[d]
	}
	return tools.ToJSON(map[string]any{
		"seat":       label,
		"dimensions": dims,
		"how_to_read": "Candidates with a record here come first, the best record first; then available models with none (on_trial). " +
			"scores_by_dimension counts the levels the user gave. platform_record is what the platform logged (failed commands, made-up tool names, " +
			"reaching into other tasks' folders, blockers, criteria the team claimed without evidence…). user_notes are the user's own words.",
		"candidates": dossier.Candidates(entries, track, kind, avail),
	}), nil
}
