package orchestrator

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// Attachments in conversations: images go to the model as images (when it
// accepts them); documents go as the text extracted when they were
// uploaded. The Commander can hand attachments to the teams it sends out.

const (
	attachFileChars  = 40000  // extracted text shown to the model per file
	attachTotalChars = 120000 // and per message
	maxAttachments   = 10
)

// loadAttachments returns the attachments with these IDs, checking they
// belong to the conversation (and, for a new message, are not sent yet).
func (m *ChatManager) loadAttachments(ctx context.Context, convID string, ids []string, unsent bool) ([]store.AttachmentData, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > maxAttachments {
		return nil, badRequest("At most %d attachments per message", maxAttachments)
	}
	atts, err := m.st.ListAttachments(ctx, ids)
	if err != nil {
		return nil, err
	}
	if len(atts) != len(slices.Compact(slices.Sorted(slices.Values(ids)))) {
		return nil, badRequest("The attachment does not exist or was deleted")
	}
	for _, a := range atts {
		if a.ConversationID != convID || (unsent && a.Sent) {
			return nil, badRequest("Attachment \"%s\" does not belong to this conversation", a.Name)
		}
	}
	return atts, nil
}

// userInput builds what the model receives for a user message.
func userInput(text string, atts []store.AttachmentData, vision bool) (string, []provider.Image) {
	if len(atts) == 0 {
		return text, nil
	}
	var b strings.Builder
	b.WriteString(text)
	var images []provider.Image
	budget := attachTotalChars
	for i, a := range atts {
		fmt.Fprintf(&b, "\n\n【附件 %d：%s（%s；编号 %s）】", i+1, a.Name, attachmentInfo(a.Attachment), a.ID)
		switch {
		case a.Kind == core.AttachImage && vision:
			images = append(images, provider.Image{MediaType: a.MIME, Data: a.Data})
			b.WriteString("图片已随消息附上。")
		case a.Kind == core.AttachImage:
			b.WriteString("当前模型不能识别图片，这张图片没有发给你。")
		case a.Text == "":
			b.WriteString("没有可以放进对话的文字内容。")
		default:
			t := a.Text
			limit := min(attachFileChars, budget)
			if r := []rune(t); len(r) > limit {
				t = string(r[:limit]) + fmt.Sprintf("\n……（只显示前 %d 字，全文约 %d 字）", limit, len(r))
			}
			budget -= utf8.RuneCountInString(t)
			b.WriteString("\n" + t + "\n【附件 " + fmt.Sprint(i+1) + " 结束】")
		}
	}
	b.WriteString("\n\n（派团队或单个智能体执行任务时，可以把附件编号填进 attachments，附件会交给他们。）")
	return b.String(), images
}

func attachmentInfo(a core.Attachment) string {
	parts := []string{}
	if a.Info != "" {
		parts = append(parts, a.Info)
	} else if a.Kind == core.AttachImage {
		parts = append(parts, "图片")
	}
	parts = append(parts, humanSize(a.Size))
	return strings.Join(parts, "，")
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}

// StartFile is an attachment handed to a run.
type StartFile struct {
	Name, Info, Text string
	Kind             string
	Data             []byte
}

var unsafeName = tools.UnsafeName

func safeFileName(name string, i int) string { return tools.SafeFileName(name, i) }

// filesNote tells a run's agents where the user's files are (or, without
// sandboxes, gives them the extracted text).
func filesNote(files []StartFile, dir string, sandboxOn bool) string {
	if len(files) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n【用户提供的附件】")
	for i, f := range files {
		info := f.Info // includes the size
		if info == "" {
			info = humanSize(int64(len(f.Data)))
		}
		if sandboxOn {
			fmt.Fprintf(&b, "\n- %s/%s（%s）", dir, safeFileName(f.Name, i), info)
			continue
		}
		fmt.Fprintf(&b, "\n- %s（%s）", f.Name, info)
		if f.Text != "" {
			t := []rune(f.Text)
			fmt.Fprintf(&b, "：\n%s", string(t[:min(len(t), 20000)]))
		}
	}
	if sandboxOn {
		b.WriteString("\n有电脑（沙箱）的成员可以直接读取和处理这些文件，例如用 Python 解析表格或 PDF。")
	}
	return b.String()
}

// placeFiles copies a run's attachments into its team NAS (or the single
// researcher's workspace).
func (r *Runner) placeFiles(ctx context.Context, rs *runState, team bool, files []StartFile) {
	if len(files) == 0 || !rs.sandboxOn {
		return
	}
	agent, dir := "researcher", "attachments"
	if team {
		agent, dir = "", "/nas/attachments"
	}
	for i, f := range files {
		if err := r.computers.Attach(ctx, runView{rs}, agent, dir+"/"+safeFileName(f.Name, i), f.Data); err != nil {
			r.log.Warn("copy attachment into the run", "run", rs.id, "file", f.Name, "err", err)
		}
	}
}

// placeChatFiles puts what the user attached to a message on the Commander's
// computer, and says where.
func (r *Runner) placeChatFiles(ctx context.Context, rs *runState, atts []store.AttachmentData) string {
	if !rs.sandboxOn {
		return ""
	}
	var at []string
	for i, f := range atts {
		if len(f.Data) == 0 {
			continue
		}
		p := "/workspace/attachments/" + safeFileName(f.Name, i)
		if err := r.computers.Attach(ctx, runView{rs}, "commander", p, f.Data); err != nil {
			r.log.Warn("copy attachment to the commander's computer", "conversation", rs.id, "file", f.Name, "err", err)
			continue
		}
		at = append(at, p)
	}
	if len(at) == 0 {
		return ""
	}
	return "\n\n（附件也放在你的电脑上：" + strings.Join(at, "、") + "）"
}
