package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/tools"
)

// echoSession is a model that calls the last tool result as a tool, as
// codestral did in run 01a1d0f4 ("ERROR: HTTP 404", then
// `unknown tool "ERROR: HTTP 404"`, …).
type echoSession struct {
	last  string
	turns int
}

func (s *echoSession) AddUserText(string) {}
func (s *echoSession) AddToolResults(rs []provider.ToolResult) {
	if len(rs) > 0 {
		s.last = rs[0].Content
	}
}
func (s *echoSession) Next(context.Context, func(provider.Delta)) (*provider.Turn, error) {
	s.turns++
	return &provider.Turn{Stop: core.StopToolUse, ToolCalls: []core.ToolCall{{ID: "x", Name: s.last, Input: json.RawMessage(`{}`)}}}, nil
}
func (s *echoSession) History() json.RawMessage                { return nil }
func (s *echoSession) Restore(json.RawMessage) error           { return nil }
func (s *echoSession) AddUserContent(string, []provider.Image) {}
func (s *echoSession) AddAssistant(string, []core.ToolCall)    {}

func TestAModelCallingMadeUpToolsIsStopped(t *testing.T) {
	sess := &echoSession{last: "ERROR: HTTP 404"}
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints, MaxTurns: 50,
		Sessions: func(config.Endpoint, provider.SessionConfig) (provider.Session, error) { return sess, nil }})
	rs := &runState{id: "run-e", r: r}
	ep, _ := testEndpoints.Get("mock")
	a, err := r.newAgent(rs, seat{info: core.TeamAgent{ID: "member-1"}, ep: ep, model: ep.Models[0]}, sysPrompt{text: "x"},
		tools.NewRegistry(fakeTool{"web_search", func(json.RawMessage) (string, error) { return "{}", nil }}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.runTask(context.Background(), "go")
	if err == nil || !strings.Contains(err.Error(), "不存在的工具") {
		t.Fatalf("a stuck model must be stopped: %v", err)
	}
	if sess.turns != maxBogusTurns {
		t.Fatalf("stopped after %d turns, want %d", sess.turns, maxBogusTurns)
	}
	if !strings.Contains(sess.last, "工具名只能是这些之一：web_search") {
		t.Fatalf("the model must be told the real tool names: %s", sess.last)
	}
}
