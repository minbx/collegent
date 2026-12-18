package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store"
)

func addAttachment(cs *chatStore, id, conv, kind, name, text string) {
	cs.cmu.Lock()
	defer cs.cmu.Unlock()
	cs.atts[id] = store.AttachmentData{
		Attachment: core.Attachment{ID: id, ConversationID: conv, Name: name, Kind: kind, MIME: "image/png", Size: 3, Info: "文本"},
		Data:       []byte("abc"), Text: text,
	}
}

func TestUserInputWithAttachments(t *testing.T) {
	atts := []store.AttachmentData{
		{Attachment: core.Attachment{ID: "a1", Name: "数据.csv", Kind: core.AttachFile, Info: "文本", Size: 10}, Text: "年份,销量\n2025,10"},
		{Attachment: core.Attachment{ID: "a2", Name: "图.png", Kind: core.AttachImage, MIME: "image/png", Size: 3}, Data: []byte("png")},
	}
	text, images := userInput("看看这些", atts, true)
	if len(images) != 1 || !strings.Contains(text, "年份,销量") || !strings.Contains(text, "编号 a1") || !strings.Contains(text, "编号 a2") {
		t.Fatalf("input: %q images: %d", text, len(images))
	}
	text, images = userInput("看看这些", atts, false)
	if len(images) != 0 || !strings.Contains(text, "不能识别图片") {
		t.Fatalf("a model without vision gets a note instead of the image: %q", text)
	}
	long := []store.AttachmentData{{Attachment: core.Attachment{ID: "a3", Name: "长.txt", Kind: core.AttachFile}, Text: strings.Repeat("字", attachFileChars+10)}}
	if text, _ := userInput("", long, true); !strings.Contains(text, "只显示前") {
		t.Fatal("long documents are cut")
	}
}

func TestChatAttachmentsReachTheTeam(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("cf")
	addAttachment(cs, "11111111-2222-3333-4444-555555555555", "cf", core.AttachFile, "名单.csv", "姓名,部门")
	addAttachment(cs, "other-conv", "elsewhere", core.AttachFile, "x.txt", "x")
	ctx := context.Background()

	if err := m.Send(ctx, "cf", "u1", "alice", "看看", "other-conv"); err == nil {
		t.Fatal("an attachment from another conversation must be refused")
	}
	n := len(cs.convEvents("cf", core.EvChatTurnFinished))
	if err := m.Send(ctx, "cf", "u1", "alice", "派红队调研这份名单", "11111111-2222-3333-4444-555555555555"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "reply", func() bool { return len(cs.convEvents("cf", core.EvChatTurnFinished)) > n })
	evs := cs.convEvents("cf", core.EvChatUser)
	var p core.ChatUserPayload
	_ = json.Unmarshal(evs[len(evs)-1].Payload, &p)
	if len(p.Attachments) != 1 || p.Attachments[0].Name != "名单.csv" {
		t.Fatalf("chat.user must list the attachments: %+v", p)
	}
	if !cs.atts["11111111-2222-3333-4444-555555555555"].Sent {
		t.Fatal("attachment should be marked sent")
	}
	if err := m.Send(ctx, "cf", "u1", "alice", "再发一次", "11111111-2222-3333-4444-555555555555"); err == nil {
		t.Fatal("a sent attachment cannot be sent again")
	}
	runs, _ := cs.ListRuns(ctx, "", 10)
	if len(runs) != 1 || !strings.Contains(runs[0].Prompt, "用户提供的附件") || !strings.Contains(runs[0].Prompt, "姓名,部门") {
		t.Fatalf("the team should get the attachment (as text without sandboxes): %+v", runs)
	}
}
