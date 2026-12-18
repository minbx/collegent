package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"unicode/utf8"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
)

// maxReplayRuns caps how many runs one replay loads (the most recent ones).
const maxReplayRuns = 400

// replay serves ?project= (all its runs) or ?mission= (one mission's runs).
func (s *Server) replay(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx := r.Context()
	var runs []core.Run
	var missions []core.Mission
	if id := r.URL.Query().Get("mission"); id != "" {
		m, err := s.Store.GetMission(ctx, id)
		if err != nil {
			writeErr(w, http.StatusNotFound, "Task not found")
			return
		}
		if runs, err = s.Store.ListMissionRuns(ctx, id); err != nil {
			s.internal(w, err)
			return
		}
		missions = []core.Mission{m}
	} else {
		project, ok := s.projectFilter(w, r)
		if !ok {
			return
		}
		var err error
		if runs, err = s.Store.ListRuns(ctx, project, maxReplayRuns); err != nil {
			s.internal(w, err)
			return
		}
		if missions, err = s.Store.ListMissions(ctx, project, maxReplayRuns); err != nil {
			s.internal(w, err)
			return
		}
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].CreatedAt.Before(runs[j].CreatedAt) })
	ids := make([]string, 0, len(runs))
	for i := range runs {
		ids = append(ids, runs[i].ID)
		// the replay does not need the outputs
		runs[i].FinalText, runs[i].Report, runs[i].Tools = "", nil, nil
	}
	evs, err := s.Store.ListEventsOfRuns(ctx, ids)
	if err != nil {
		s.internal(w, err)
		return
	}
	out := evs[:0]
	for _, ev := range evs {
		if slim, ok := slimEvent(ev); ok {
			out = append(out, slim)
		}
	}
	if runs == nil {
		runs = []core.Run{}
	}
	if missions == nil {
		missions = []core.Mission{}
	}
	if out == nil {
		out = []core.Event{}
	}
	writeJSON(w, http.StatusOK, ReplayData{Runs: runs, Missions: missions, Events: out})
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// slimEvent keeps the fields a timeline uses and drops the bulk.
func slimEvent(ev core.Event) (core.Event, bool) {
	var p map[string]any
	if json.Unmarshal(ev.Payload, &p) != nil {
		return ev, true
	}
	str := func(k string, n int) {
		if v, ok := p[k].(string); ok {
			p[k] = clip(v, n)
		}
	}
	switch ev.Type {
	case core.EvLLMDelta:
		return ev, false
	case core.EvAgentStarted:
		delete(p, "system")
		delete(p, "tools")
		if a, ok := p["agent"].(map[string]any); ok {
			delete(a, "duty")
		}
	case core.EvRunCreated:
		str("prompt", 200)
		if as, ok := p["agents"].([]any); ok {
			for _, x := range as {
				if a, ok := x.(map[string]any); ok {
					delete(a, "duty")
				}
			}
		}
	case core.EvLLMCompleted:
		str("text", 120)
		delete(p, "thinking")
		if calls, ok := p["tool_calls"].([]any); ok {
			for _, c := range calls {
				if m, ok := c.(map[string]any); ok {
					delete(m, "input")
				}
			}
		}
	case core.EvToolCalled:
		if in, ok := p["input"].(map[string]any); ok {
			for k, v := range in {
				switch x := v.(type) {
				case string:
					in[k] = clip(x, 200)
				case float64, bool, nil:
				default:
					delete(in, k) // lists and objects (file contents, team configs…)
				}
			}
		}
	case core.EvToolResult:
		delete(p, "content")
		delete(p, "meta")
	case core.EvMessageSent:
		str("text", 300)
	case core.EvNoteAdded, core.EvNoteReviewed:
		if n, ok := p["note"].(map[string]any); ok {
			if v, ok := n["content"].(string); ok {
				n["content"] = clip(v, 300)
			}
		}
	case core.EvMemoWritten:
		if m, ok := p["memo"].(map[string]any); ok {
			if v, ok := m["content"].(string); ok {
				m["content"] = clip(v, 200)
			}
		}
	case core.EvReportSubmitted:
		if rep, ok := p["report"].(map[string]any); ok {
			p["report"] = map[string]any{"confidence": rep["confidence"], "summary": "", "findings": []any{}, "dissent": []any{}, "open_questions": []any{}}
		}
	case core.EvRunFinished:
		delete(p, "final_text")
		str("error", 200)
	case core.EvAgentError:
		str("message", 300)
	}
	b, err := json.Marshal(p)
	if err != nil {
		return ev, true
	}
	ev.Payload = b
	return ev, true
}
