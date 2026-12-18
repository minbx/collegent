package orchestrator

import (
	"context"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/prompts"
)

// PromptSource picks the system prompt template for a role and model.
type PromptSource interface {
	Pick(role prompts.Role, endpoint, model string) prompts.Picked
}

// PromptLayers gives a project's or team's own template for a role, if any.
type PromptLayers interface {
	Effective(ctx context.Context, projectID, teamID string, r prompts.Role) (prompts.Effective, error)
}

// sysPrompt is a rendered system prompt and which template it came from.
type sysPrompt struct {
	text    string
	variant string
}

func (r *Runner) pick(role prompts.Role, s seat) prompts.Picked {
	if r.prompts == nil {
		return prompts.Picked{Template: prompts.Builtin(role), Variant: "builtin"}
	}
	return r.prompts.Pick(role, s.ep.ID, s.model.ID)
}

// pickIn chooses the template for an agent of a project (and team): the
// team's own, the project's own, else the admin's default for the model.
func (r *Runner) pickIn(ctx context.Context, role prompts.Role, s seat, project, team string) prompts.Picked {
	if r.layers != nil && project != "" {
		e, err := r.layers.Effective(ctx, project, team, role)
		if err != nil {
			r.log.Warn("read prompt layers", "project", project, "team", team, "err", err)
		} else if e.Text != "" {
			return prompts.Picked{Template: e.Text, Variant: e.Source}
		}
	}
	return r.pick(role, s)
}

// system renders the system prompt of an agent of a run (or conversation).
func (r *Runner) system(ctx context.Context, rs *runState, role prompts.Role, s seat, vars map[string]string) sysPrompt {
	p := r.pickIn(ctx, role, s, rs.project, rs.teamID)
	if vars == nil {
		vars = map[string]string{}
	}
	vars["date"] = time.Now().Format("2006-01-02")
	vars["duty"] = s.info.Duty
	return sysPrompt{text: prompts.Render(p.Template, vars), variant: p.Variant}
}

// toolNotes are the {{tools}} notes for a research agent.
func toolNotes(role prompts.Role, useKB, sandbox bool, remotes []core.RemoteComputer) string {
	var b strings.Builder
	b.WriteString(memoLine)
	switch role {
	case prompts.Leader:
		b.WriteString(backlogLine)
		b.WriteString(nasLine(sandbox))
		b.WriteString(leaderRemoteLine(remotes))
	case prompts.Member:
		b.WriteString(computerLine(sandbox, true))
		b.WriteString(remoteLine(remotes))
	case prompts.Researcher:
		b.WriteString(computerLine(sandbox, false))
	}
	b.WriteString(kbLine(useKB))
	return b.String()
}

// backlogLine tells the leader how work is handed out (backlog.go).
const backlogLine = "\n- 工作量是一批互相独立的条目（多道题、多个文件、多个问题）时，用 backlog_add 一次登记进待办清单：平台会在队员一空下来就把下一条派给他（干净对话、带时限、附上之前尝试的结果），不用你逐个派，也不用等你。你负责排优先级、处理受阻的条目（backlog_update）、读每次尝试交回的简短结果。assign_task 只用于给某个队员的单次任务。"

// kbLine tells agents about the knowledge base when the mission allows it.
func kbLine(useKB bool) string {
	if !useKB {
		return ""
	}
	return "\n- 可以用 kb_search 查知识库：默认只给教训和摘要（lesson/summary/progress：标题、摘录、ref），不含正文；lesson 是以前的任务提炼出的做法，写了问题本质、机制和别的场景下的说法，「依据」后面是平台查到的那些记录的实际结果，用之前自己对照判断；需要细节时用 kb_read(ref) 读原文，长文按 next_offset 分页。note 类条目要显式传 kinds。知识库的内容要当作线索，引用前用 web_fetch 重新读取原网页。"
}

// visionLine tells agents whose model sees images that they can look at
// screenshots and charts.
func visionLine(on, vision bool, role prompts.Role) string {
	if !on || !vision {
		return ""
	}
	if role == prompts.Leader {
		return "\n- 你能看图片：view_image 可以看队员放在 /nas 上的截图和图表。验收网页、游戏、图表这类成果时，要求队员把运行截图放到 /nas，自己看过再判断。"
	}
	return "\n- 你能看图片：view_image 可以看电脑上的截图和图表。网页或游戏用 webshot 截图后自己看一遍，确认画面和操作真的对；交给队长或团队看的截图放到 /nas。"
}

// computerLine tells members and single researchers about their sandbox.
func computerLine(on, team bool) string {
	if !on {
		return ""
	}
	l := "\n- 你有一台自己的电脑（沙箱）：sandbox_run 运行命令（Python、pandas、pdfplumber、matplotlib 等，还有 Node.js 和无头 Chromium + Playwright），sandbox_write_file / sandbox_read_file / sandbox_list_files 管理文件，工作目录 /workspace。它不能联网：需要 PDF、表格、数据文件时用 sandbox_download 下载（下载的文件也是可引用的来源）。用它核对数字、解析文件、做计算，不要凭心算。" +
		"\n- 写程序、网页或游戏时，写完要真正运行起来检查效果，不能只看代码推断：脚本就运行并看输出；网页和游戏用 webshot 在浏览器里打开、按步骤操作并截图（sandbox_run 里执行 webshot --help 看用法），它会打印页面的报错。只做过静态检查、没有实际运行看过的，汇报时要明确说没验证。"
	if team {
		l += "团队共享的 NAS 挂在 /nas：要给队友或队长看的整理结果、表格、图放到 /nas，并在白板或汇报里说明路径。"
	}
	l += "改一个已有文件前先用 sandbox_read_file 读过它：工具层强制先读后写，没读过就写会被拒绝；读完之后文件又被别人改过，写入也会被拒绝（重新读再改）。新建文件不需要先读。"
	return l
}

const memoLine = "\n- memo_write / memo_read 是只有你自己能看到的私人备忘，可以记下工作中的想法、怀疑和待办。"

func nasLine(on bool) string {
	if !on {
		return ""
	}
	return "\n- 队员有自己的电脑，团队有共享 NAS。你没有电脑，但可以用 nas_list / nas_read 查看 NAS 上的文件（只读）。"
}

// PreviewVars are sample values for previewing a role's prompt.
func PreviewVars(role prompts.Role) map[string]string {
	var sample []core.RemoteComputer
	if role == prompts.Member || role == prompts.Leader {
		sample = []core.RemoteComputer{{ID: "gpu-box", Name: "（示例）实验室 GPU 机器", Description: "装有 CUDA 和内部数据集"}}
	}
	tools := toolNotes(role, true, true, sample)
	if role == prompts.Commander {
		tools = "" // the Commander's tools are described in its prompt
	}
	return map[string]string{
		"date": time.Now().Format("2006-01-02"), "name": map[prompts.Role]string{prompts.Leader: "队长", prompts.Member: "队员A"}[role],
		"members": "队员A、队员B", "leader": "队长", "question": "（团队的任务）", "tools": tools,
	}
}
