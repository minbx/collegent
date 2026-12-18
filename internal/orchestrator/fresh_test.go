package orchestrator

import (
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/provider"
)

// Members that carried one conversation across a whole category of
// challenges reached 150-230 thousand tokens; a fresh task starts clean.
func TestForgetStartsClean(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	sess, err := provider.New(config.Endpoint{Protocol: config.ProtoOpenAIChat, BaseURL: "http://x", APIKey: "k"},
		provider.SessionConfig{Model: config.Model{ID: "m"}, System: "你是队员"})
	if err != nil {
		t.Fatal(err)
	}
	a := &agent{rs: &runState{r: r, id: "run-1"}, sess: sess}
	a.sess.AddUserText("第 3 题的长长的过程")
	a.forget()
	h := string(a.sess.History())
	if strings.Contains(h, "第 3 题") || !strings.Contains(h, "你是队员") {
		t.Fatalf("earlier tasks gone, instructions kept: %s", h)
	}
}
