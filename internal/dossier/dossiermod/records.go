package dossiermod

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/runrec"
)

// agentRecords works out each seat's records. A seat whose model was
// replaced has one record per model: what happened before the switch is
// the old model's.
func agentRecords(run core.Run, evs []core.Event, tr module.Traits) []core.AgentRecord {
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
			case tr.Kind(p.Name) == module.KindCommand:
				f.Commands++
				if c := runrec.Parse(ev.AgentID, ev.ID, core.ToolCall{Name: p.Name}, p.Content, p.IsError); !c.OK() {
					f.FailedCommands++
				}
			case tr.Kind(p.Name) == module.KindWrite:
				f.HandWrites++
			}
			if strings.Contains(p.Content, runrec.OtherRunWarning) {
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
