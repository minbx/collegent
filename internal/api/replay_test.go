package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
)

func TestSlimEventDropsBulk(t *testing.T) {
	ev := func(typ core.EventType, p any) core.Event {
		b, _ := json.Marshal(p)
		return core.Event{Type: typ, Payload: b}
	}
	long := strings.Repeat("长", 5000)
	cases := []struct {
		in       core.Event
		keep     bool
		mustHave []string
		mustNot  []string
	}{
		{ev(core.EvLLMDelta, map[string]any{"text": "x"}), false, nil, nil},
		{ev(core.EvAgentStarted, map[string]any{"agent": map[string]any{"id": "leader", "name": "队长", "duty": "secret duty"}, "system": long, "tools": []string{"a"}}), true, []string{`"leader"`, `"队长"`}, []string{"secret duty", "system", "tools"}},
		{ev(core.EvLLMCompleted, map[string]any{"turn": 1, "text": long, "thinking": long, "tool_calls": []any{map[string]any{"id": "c", "name": "web_fetch", "input": map[string]any{"url": long}}}}), true, []string{`"web_fetch"`, `"turn":1`}, []string{"thinking", "input"}},
		{ev(core.EvToolCalled, map[string]any{"call_id": "c", "name": "sandbox_write_file", "input": map[string]any{"path": "/nas/a.txt", "content": long, "files": []any{1, 2}}}), true, []string{"/nas/a.txt"}, []string{"files"}},
		{ev(core.EvToolResult, map[string]any{"call_id": "c", "content": long, "is_error": true, "duration_ms": 5}), true, []string{`"is_error":true`}, []string{"content"}},
		{ev(core.EvRunFinished, map[string]any{"status": "succeeded", "final_text": long}), true, []string{"succeeded"}, []string{"final_text"}},
	}
	for i, c := range cases {
		out, keep := slimEvent(c.in)
		if keep != c.keep {
			t.Fatalf("case %d: keep = %v", i, keep)
		}
		if !keep {
			continue
		}
		s := string(out.Payload)
		if len(s) > 2000 {
			t.Errorf("case %d: still %d bytes", i, len(s))
		}
		for _, w := range c.mustHave {
			if !strings.Contains(s, w) {
				t.Errorf("case %d: lost %s in %s", i, w, s)
			}
		}
		for _, w := range c.mustNot {
			if strings.Contains(s, w) {
				t.Errorf("case %d: kept %s", i, w)
			}
		}
	}
}
