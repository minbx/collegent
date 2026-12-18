package orchestrator

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
)

// Members message each other. Everything between members used to pass
// through the leader: in the hidden-profile exercises (01a282f7…01a2830c)
// members sent each other nothing, nobody asked anyone for a fact, and in
// two of four runs a member's finding never reached a teammate who needed
// it. A member now writes to a teammate by name (send_message to=…); it
// reaches them after their next tool call, or wakes them when idle so they
// can answer. The leader gets a copy of every exchange with its next tool
// results, so it keeps the whole picture, and the run page shows each
// message as an arrow between the two members. A tool setting
// (no_member_chat) turns it off for a comparison run.

const (
	chatPerWindow = 8 // messages one member may send teammates per window
	chatWindow    = 10 * time.Minute
	chatWakeGap   = time.Minute // an idle member is woken for teammates' messages at most this often
	chatCopyRunes = 160
)

// chatOn says whether members may message each other in this run.
func (t *teamRun) chatOn() bool {
	s := t.rs.kit.Snapshot
	return s == nil || !s.Settings.NoMemberChat
}

// sendToTeammate delivers a member's message to a teammate.
func (t *teamRun) sendToTeammate(from string, to *member, text string) (string, error) {
	if from == to.id {
		return "", errors.New("that is you")
	}
	sender := t.memberByID(from)
	if sender == nil {
		return "", errors.New("only members message teammates")
	}
	now := time.Now()
	sender.mu.Lock()
	keep := sender.chatTimes[:0]
	for _, at := range sender.chatTimes {
		if now.Sub(at) < chatWindow {
			keep = append(keep, at)
		}
	}
	sender.chatTimes = keep
	if len(sender.chatTimes) >= chatPerWindow {
		sender.mu.Unlock()
		return "", fmt.Errorf("at most %d messages to teammates per %d minutes; put what everyone needs on the whiteboard", chatPerWindow, int(chatWindow.Minutes()))
	}
	sender.chatTimes = append(sender.chatTimes, now)
	sender.mu.Unlock()

	t.rs.emit(from, 0, core.EvMessageSent, core.MessageSentPayload{From: from, To: to.id, Kind: core.MsgMessage, Text: text})
	to.deliver(inboxMsg{From: from, FromName: sender.name, Kind: core.MsgMessage, Text: text + "\n（回复用 send_message，to 填「" + sender.name + "」）"}, func() bool {
		to.mu.Lock()
		defer to.mu.Unlock()
		if time.Since(to.lastChatWake) < chatWakeGap {
			return false
		}
		to.lastChatWake = time.Now()
		return true
	})
	t.mu.Lock()
	t.chatNews = append(t.chatNews, fmt.Sprintf("%s → %s：%s", sender.name, to.name, clipLine(text, chatCopyRunes)))
	t.mu.Unlock()
	t.nudgeLeader(true)
	return fmt.Sprintf("已发给%s（对方下一次调用工具后看到；空闲的话会被叫醒来处理）。%s也会收到一份抄送。", to.name, t.leader.info.Name), nil
}

// takeChatNews is the leader's copy of what members said to each other
// since its last tool call.
func (t *teamRun) takeChatNews() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.chatNews) == 0 {
		return ""
	}
	s := "\n【队员之间的消息（抄送给你）】\n" + strings.Join(t.chatNews, "\n")
	t.chatNews = nil
	return s
}

// chatLine tells members they can write to each other, when they can.
func chatLine(on bool) string {
	if !on {
		return ""
	}
	return "\n- 可以直接给队友发消息：send_message 的 to 填队友的名字。缺某个事实、想核对对方手里的记录、或者发现了对方正在做的事用得上的东西，直接问或直接告诉对方，不用绕组长；组长会收到抄送。收到队友的问题要回答。"
}
