package orchestrator

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// settingsSource gives the settings as they are now.
type settingsSource struct{ set core.ToolSettings }

func (s *settingsSource) Research() (toolcfg.Kit, error) {
	return toolcfg.Kit{Snapshot: &core.ToolSnapshot{Settings: s.set}, Budget: tools.NewBudget(0)}, nil
}

// A conversation goes on for weeks: its Commander gets a computer when an
// admin turns them on, and loses it when they are turned off.
func TestCommandersComputerFollowsTheSettings(t *testing.T) {
	cs, src := newChatStore(*testTeam(1)), &settingsSource{set: toolcfg.Defaults()}
	src.set.SandboxEnabled = false
	log := &sessionLog{}
	r := New(onSandbox(Options{Store: cs, Bus: eventbus.New(), Endpoints: testEndpoints, Tools: src, RunTimeout: time.Minute, Sessions: log.open}, &fakeSandbox{}))
	t.Cleanup(func() { r.Shutdown(5 * time.Second) })
	m := NewChatManager(r, cs, mockCommander)
	cs.addConv("c")
	has := func() bool {
		cfgs := log.all()
		return strings.Contains(renderSession(cfgs[len(cfgs)-1]), "## sandbox_run")
	}
	say(t, cs, m, "c", "你好")
	if has() {
		t.Fatal("sandboxes are off")
	}
	src.set.SandboxEnabled = true
	say(t, cs, m, "c", "再来")
	if !has() {
		t.Fatal("sandboxes are on now")
	}
	n := len(log.all())
	say(t, cs, m, "c", "再来")
	if len(log.all()) != n {
		t.Fatal("made again although nothing changed")
	}
}

func TestChatFilesReachTheCommandersComputer(t *testing.T) {
	fs := &fakeSandbox{}
	r := New(onSandbox(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints}, fs))
	atts := []store.AttachmentData{{Attachment: core.Attachment{Name: "app.log"}, Data: []byte("boom")}, {Attachment: core.Attachment{Name: "empty"}}}
	rs := &runState{id: "c", r: r, conv: true}
	if r.placeChatFiles(context.Background(), rs, atts) != "" || len(fs.files) != 0 {
		t.Fatal("without a computer there is nowhere to put them")
	}
	rs.sandboxOn = true
	if note := r.placeChatFiles(context.Background(), rs, atts); !strings.Contains(note, "/workspace/attachments/app.log") || strings.Contains(note, "empty") {
		t.Fatalf("note: %q", note)
	}
	if fs.files["c/commander/attachments/app.log"] != "boom" {
		t.Fatalf("files: %v", fs.files)
	}
}

// The user waits while a reply goes on; the Commander is told, once each.
func TestTheCommanderIsToldTheUserWaits(t *testing.T) {
	now := time.Now()
	cs := &chatState{busy: true, began: now}
	if n := cs.waitingNote(now.Add(9 * time.Minute)); n != "" {
		t.Fatalf("nothing to say yet: %q", n)
	}
	cs.queue = []queuedMsg{{text: "还有"}, {text: "通知", notice: true}}
	if n := cs.waitingNote(now.Add(time.Minute)); !strings.Contains(n, "1 条消息") {
		t.Fatalf("a message waits: %q", n)
	}
	cs.excuse(5 * time.Minute) // waiting for the user's approval
	if n := cs.waitingNote(now.Add(12 * time.Minute)); n != "" {
		t.Fatalf("the user's own time does not count: %q", n)
	}
	if n := cs.waitingNote(now.Add(16 * time.Minute)); !strings.Contains(n, "11 分钟") {
		t.Fatalf("a long reply: %q", n)
	}
	if n := cs.waitingNote(now.Add(30 * time.Minute)); n != "" {
		t.Fatalf("said once: %q", n)
	}
}
