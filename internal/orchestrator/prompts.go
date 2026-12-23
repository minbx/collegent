package orchestrator

import (
	"context"
	"time"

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

// toolNotes are the {{tools}} notes for a research agent; the modules'
// notes (their computers, the team's remote computers, the knowledge base,
// …) follow them.
func toolNotes(role prompts.Role) string {
	if role == prompts.Leader {
		return memoLine + backlogLine
	}
	return memoLine
}

// backlogLine tells the leader how work is handed out (backlog.go).
const backlogLine = "\n- 工作量是一批互相独立的条目（多道题、多个文件、多个问题）时，用 backlog_add 一次登记进待办清单：平台会在队员一空下来就把下一条派给他（干净对话、带时限、附上之前尝试的结果），不用你逐个派，也不用等你。你负责排优先级、处理受阻的条目（backlog_update）、读每次尝试交回的简短结果。assign_task 只用于给某个队员的单次任务。"

const memoLine = "\n- memo_write / memo_read 是只有你自己能看到的私人备忘，可以记下工作中的想法、怀疑和待办。"

// PreviewVars are sample values for previewing a role's prompt.
func (r *Runner) PreviewVars(role prompts.Role) map[string]string {
	tools := r.previewLines(role, map[string]string{"notes": toolNotes(role)})
	if role == prompts.Commander {
		tools = "" // the Commander's tools are described in its prompt
	}
	return map[string]string{
		"date": time.Now().Format("2006-01-02"), "name": map[prompts.Role]string{prompts.Leader: "队长", prompts.Member: "队员A"}[role],
		"members": "队员A、队员B", "leader": "队长", "question": "（团队的任务）", "tools": tools,
	}
}
