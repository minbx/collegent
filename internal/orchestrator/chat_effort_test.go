package orchestrator

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/provider"
)

// TestConversationEffort: the effort a conversation chose replaces the
// model's own from the next message on; "" goes back to the model's; a level
// the model's protocol does not take is ignored. Changing it rebuilds the
// session but keeps the saved transcript's key, so the history is restored.
func TestConversationEffort(t *testing.T) {
	eps := fakeEndpoints{
		"think": {ID: "think", Name: "Think", Protocol: config.ProtoAnthropic, APIKey: "k", MaxConcurrency: 2,
			Models: []config.Model{{ID: "m", Effort: "high"}}},
	}
	var mu sync.Mutex
	var sent []string // the effort of every Commander session built
	sessions := func(_ config.Endpoint, cfg provider.SessionConfig) (provider.Session, error) {
		if len(cfg.Tools) > 0 { // the Commander; titling runs without tools, always at low
			mu.Lock()
			sent = append(sent, cfg.Model.Effort)
			mu.Unlock()
		}
		// Answer like the mock Commander does.
		cfg.Model = config.Model{ID: "mock-researcher"}
		return provider.New(config.Endpoint{Protocol: config.ProtoMock}, cfg)
	}
	cs := newChatStore(*testTeam(1))
	r := New(Options{Store: cs, Bus: eventbus.New(), Endpoints: eps, Sessions: sessions, BaseTools: webTools(cs.memStore), RunTimeout: time.Minute})
	t.Cleanup(func() { r.Shutdown(5 * time.Second) })
	m := NewChatManager(r, cs, func(context.Context) (core.CommanderModel, error) {
		return core.CommanderModel{Endpoint: "think", Model: "m"}, nil
	})
	cs.cmu.Lock()
	cs.convs["e"] = core.Conversation{ID: "e", Endpoint: "think", Model: "m", Status: core.ConversationIdle}
	cs.cmu.Unlock()
	setEffort := func(e string) {
		cs.cmu.Lock()
		c := cs.convs["e"]
		c.Effort = e
		cs.convs["e"] = c
		cs.cmu.Unlock()
	}

	say(t, cs, m, "e", "你好")   // the model's own: high
	say(t, cs, m, "e", "再说一句") // unchanged: no rebuild
	setEffort("max")           // chosen
	say(t, cs, m, "e", "想深一点")
	setEffort("none") // OpenAI-only: ignored, back to high
	say(t, cs, m, "e", "随便说说")
	setEffort("") // back to the model's own: same level, no rebuild
	say(t, cs, m, "e", "好的")

	mu.Lock()
	got := slices.Clone(sent)
	mu.Unlock()
	if want := []string{"high", "max", "high"}; !slices.Equal(got, want) {
		t.Fatalf("sessions built with %q, want %q", got, want)
	}
	if _, saved, _ := cs.GetConversation(context.Background(), "e"); saved.NativeKey != "think|m" {
		t.Fatalf("saved history key must not depend on the effort: %q", saved.NativeKey)
	}
}

func TestValidEffort(t *testing.T) {
	for _, c := range []struct {
		p      config.Protocol
		effort string
		ok     bool
	}{
		{config.ProtoAnthropic, "", true},
		{config.ProtoAnthropic, "xhigh", true},
		{config.ProtoAnthropic, "none", false},
		{config.ProtoOpenAIChat, "minimal", true},
		{config.ProtoOpenAIChat, "extreme", false},
		{config.ProtoMock, "high", false},
		{config.ProtoMock, "", true},
	} {
		if got := config.ValidEffort(c.p, c.effort); got != c.ok {
			t.Errorf("ValidEffort(%s, %q) = %v", c.p, c.effort, got)
		}
	}
}
