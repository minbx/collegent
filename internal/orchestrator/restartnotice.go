package orchestrator

import (
	"context"
	"encoding/json"
	"time"

	"github.com/minbx/collegent/internal/core"
)

// PostNotice posts a platform notice into a conversation's chat log without
// starting the Commander: no model call, no queue entry and no change to the
// conversation's status. It is the same "platform notice" bubble the mission
// notices use (ChatUserPayload.Notice), and it is how the platform tells a
// conversation that the server is back after a restart.
func (m *ChatManager) PostNotice(ctx context.Context, convID, text string) error {
	if m == nil || convID == "" || text == "" {
		return nil
	}
	if _, _, err := m.st.GetConversation(ctx, convID); err != nil {
		return err
	}
	raw, err := json.Marshal(core.ChatUserPayload{Text: text, By: "系统", Notice: true})
	if err != nil {
		return err
	}
	ev := core.Event{ConversationID: convID, Type: core.EvChatUser, Payload: raw, TS: time.Now()}
	if err := m.r.store.AppendEvent(ctx, &ev); err != nil {
		return err
	}
	m.r.bus.Publish(ev)
	return nil
}
