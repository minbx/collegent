package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/tools"
)

// PromptEditor changes a project's or team's prompts (prompts.Layers).
type PromptEditor interface {
	PromptLayers
	Set(ctx context.Context, projectID, teamID string, r prompts.Role, text, author, reason string) (bool, error)
	Reset(ctx context.Context, projectID, teamID string, r prompts.Role, author, reason string) (bool, error)
	RecordDuties(ctx context.Context, projectID, teamID string, before, after core.TeamConfig, author, reason string) error
}

func (m *ChatManager) editor() PromptEditor {
	e, _ := m.r.layers.(PromptEditor)
	return e
}

// recordDuties keeps the history of members' duties changed by the Commander.
func (m *ChatManager) recordDuties(ctx context.Context, convID string, t core.Team, before core.TeamConfig, reason string) {
	if e := m.editor(); e != nil {
		if err := e.RecordDuties(ctx, t.ProjectID, t.ID, before, t.Config, "commander:"+convID, reason); err != nil {
			m.r.log.Warn("record duties", "team", t.ID, "err", err)
		}
	}
}

var sourceLabel = map[string]string{"team": "团队自己的", "project": "本项目的", "default": "所有项目的默认", "builtin": "内置默认"}

func roleOf(s string) (prompts.Role, error) {
	r := prompts.Role(strings.TrimSpace(s))
	if !slices.Contains([]prompts.Role{prompts.Commander, prompts.Leader, prompts.Member, prompts.Researcher}, r) {
		return "", fmt.Errorf("role must be commander, leader, member or researcher")
	}
	return r, nil
}

// seatOf finds a member of a team by name: its config and role.
func seatOf(t core.Team, name string) (core.AgentConfig, prompts.Role, int, bool) {
	name = strings.TrimSpace(name)
	if t.Config.Leader.Name == name {
		return t.Config.Leader, prompts.Leader, -1, true
	}
	for i, mb := range t.Config.Members {
		if mb.Name == name {
			return mb, prompts.Member, i, true
		}
	}
	return core.AgentConfig{}, "", 0, false
}

func clipText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…（共 " + fmt.Sprint(len(r)) + " 字）"
}

type getPromptInput struct {
	Role   string `json:"role" jsonschema:"required,enum=commander,enum=leader,enum=member,enum=researcher"`
	Team   string `json:"team,omitempty" jsonschema_description:"Team name, for that team's leader or member prompt"`
	Member string `json:"member,omitempty" jsonschema:"description=A member's name in the team: also show their duty"`
}

type setPromptInput struct {
	Role   string `json:"role" jsonschema:"required,enum=commander,enum=leader,enum=member,enum=researcher,description=commander is your own prompt (always asks the user)"`
	Team   string `json:"team,omitempty" jsonschema:"description=Team name: change that team's own template (leader or member only). Empty: the project's template"`
	Member string `json:"member,omitempty" jsonschema_description:"A member's (or the leader's) name in team: change only their duty, i.e. what they are responsible for; role is then ignored"`
	Text   string `json:"text" jsonschema:"required" jsonschema_description:"The complete new template, or the new duty (empty clears a duty). Templates may use {{date}} {{name}} {{members}} {{leader}} {{question}} {{duty}} {{tools}}; start from get_prompt"`
	Reason string `json:"reason" jsonschema:"required,description=Why; kept in the version history"`
	// RequestedByUser as in the other tools.
	RequestedByUser bool `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for this action; false when it is your own idea (the user will then be asked to approve)"`
}

type resetPromptInput struct {
	Role            string `json:"role" jsonschema:"required,enum=commander,enum=leader,enum=member,enum=researcher"`
	Team            string `json:"team,omitempty" jsonschema:"description=Team name: drop that team's own template so it uses the project's again. Empty: drop the project's template"`
	Reason          string `json:"reason" jsonschema:"required"`
	RequestedByUser bool   `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for this action; false when it is your own idea (the user will then be asked to approve)"`
}

// promptTools let the Commander read and change the prompts of its project
// and its teams, including its own.
func (m *ChatManager) promptTools(convID string, cs *chatState) []tools.Tool {
	e := m.editor()
	if e == nil {
		return nil
	}
	author := "commander:" + convID
	// template returns what an agent with this config would get, and from where.
	template := func(ctx context.Context, r prompts.Role, team string, a core.AgentConfig) prompts.Picked {
		s := seat{ep: config.Endpoint{ID: a.Endpoint}, model: config.Model{ID: a.Model}}
		return m.r.pickIn(ctx, r, s, cs.project, team)
	}
	self := func() core.AgentConfig {
		if cs.agent != nil {
			return core.AgentConfig{Endpoint: cs.agent.seat.ep.ID, Model: cs.agent.seat.model.ID}
		}
		return core.AgentConfig{}
	}
	return []tools.Tool{
		tools.NewFunc("get_prompt", "Show the system prompt template a role uses in this project (or in a team), where it comes from, and a member's duty.",
			func(ctx context.Context, _ tools.Env, in getPromptInput) (string, error) {
				r, err := roleOf(in.Role)
				if err != nil {
					return "", err
				}
				out := map[string]any{}
				var p prompts.Picked
				switch {
				case strings.TrimSpace(in.Team) != "":
					t, err := m.findTeam(ctx, cs, in.Team)
					if err != nil {
						return "", err
					}
					a := t.Config.Leader
					if strings.TrimSpace(in.Member) != "" {
						var ok bool
						if a, r, _, ok = seatOf(t, in.Member); !ok {
							return "", fmt.Errorf("团队「%s」里没有「%s」", t.Name, in.Member)
						}
						out["member"], out["duty"] = a.Name, a.Duty
					} else if r == prompts.Member && len(t.Config.Members) > 0 {
						a = t.Config.Members[0]
					}
					p = template(ctx, r, t.ID, a)
					out["team"] = t.Name
				case r == prompts.Commander:
					p = template(ctx, r, "", self())
				default:
					p = template(ctx, r, "", core.AgentConfig{})
				}
				src := sourceLabel[p.Variant]
				if src == "" {
					src = "所有项目的默认（按模型匹配的变体 " + p.Variant + "）"
				}
				out["role"], out["source"], out["template"] = string(r), src, p.Template
				return tools.ToJSON(out), nil
			}),
		tools.NewFunc("set_prompt", "Change a system prompt template of this project (any role, including your own: commander) or of one team (leader or member), or one member's duty. Takes effect for work started afterwards; your own from the next message. Every change is kept in the version history.",
			func(ctx context.Context, _ tools.Env, in setPromptInput) (string, error) {
				// A member's duty lives in the team configuration.
				if strings.TrimSpace(in.Member) != "" {
					t, err := m.findTeam(ctx, cs, in.Team)
					if err != nil {
						return "", err
					}
					a, r, i, ok := seatOf(t, in.Member)
					if !ok {
						return "", fmt.Errorf("团队「%s」里没有「%s」", t.Name, in.Member)
					}
					duty := strings.TrimSpace(in.Text)
					if err := prompts.CheckDuties(core.TeamConfig{Leader: core.AgentConfig{Name: a.Name, Duty: duty}}); err != nil {
						return "", promptErr(err)
					}
					if duty == a.Duty {
						return "职责说明没有变化。", nil
					}
					g, err := m.pass(ctx, convID, cs, gate{action: "set_prompt", title: fmt.Sprintf("修改团队「%s」中「%s」的职责说明", t.Name, a.Name),
						detail: "改为：\n" + orNone(duty) + "\n\n原来：\n" + clipText(orNone(a.Duty), 600), reason: in.Reason, explicit: in.RequestedByUser})
					if err != nil {
						return declined(err)
					}
					cfg := t.Config
					cfg.Members = slices.Clone(cfg.Members)
					if r == prompts.Leader {
						cfg.Leader.Duty = duty
					} else {
						cfg.Members[i].Duty = duty
					}
					updated, err := m.st.UpdateTeam(ctx, t.ID, t.Name, cfg)
					if err != nil {
						m.done(cs, g, nil, err.Error())
						return "", err
					}
					m.done(cs, g, nil, "")
					m.recordDuties(ctx, convID, updated, t.Config, in.Reason)
					return fmt.Sprintf("已修改「%s」的职责说明，从团队之后开始的任务生效。", a.Name), nil
				}
				r, err := roleOf(in.Role)
				if err != nil {
					return "", err
				}
				teamID, where := "", "本项目"
				if strings.TrimSpace(in.Team) != "" {
					if r == prompts.Commander || r == prompts.Researcher {
						return "", fmt.Errorf("团队只能有自己的 leader 和 member 提示词；%s 的提示词在项目层修改（不填 team）", r)
					}
					t, err := m.findTeam(ctx, cs, in.Team)
					if err != nil {
						return "", err
					}
					teamID, where = t.ID, "团队「"+t.Name+"」"
				}
				text := strings.TrimSpace(in.Text)
				before := template(ctx, r, teamID, self()).Template
				if r != prompts.Commander {
					before = template(ctx, r, teamID, core.AgentConfig{}).Template
				}
				label := map[prompts.Role]string{prompts.Commander: "主智能体（你自己）", prompts.Leader: "队长", prompts.Member: "队员", prompts.Researcher: "单智能体"}[r]
				g, err := m.pass(ctx, convID, cs, gate{action: "set_prompt", title: "修改" + where + "的" + label + "提示词",
					detail: "改为：\n" + text + "\n\n原来：\n" + clipText(before, 600), reason: in.Reason,
					explicit: in.RequestedByUser || r == prompts.Commander, always: r == prompts.Commander})
				if err != nil {
					return declined(err)
				}
				changed, err := e.Set(ctx, cs.project, teamID, r, text, author, in.Reason)
				if err != nil {
					m.done(cs, g, nil, promptErr(err).Error())
					return "", promptErr(err)
				}
				m.done(cs, g, nil, "")
				if !changed {
					return "提示词没有变化。", nil
				}
				msg := "已修改" + where + "的" + label + "提示词，从之后开始的任务生效。"
				if r == prompts.Commander {
					msg = "已修改你自己的提示词（本项目），从用户的下一条消息起生效。"
				}
				if unknown := prompts.Unknown(r, text); len(unknown) > 0 {
					msg += "注意：这些占位符这个角色用不上，会原样出现在提示词里：{{" + strings.Join(unknown, "}}、{{") + "}}。"
				}
				return msg, nil
			}),
		tools.NewFunc("reset_prompt", "Drop the project's (or a team's) own template for a role, so it inherits again: a team the project's, the project the default for all projects.",
			func(ctx context.Context, _ tools.Env, in resetPromptInput) (string, error) {
				r, err := roleOf(in.Role)
				if err != nil {
					return "", err
				}
				teamID, where, back := "", "本项目", "所有项目的默认提示词"
				if strings.TrimSpace(in.Team) != "" {
					t, err := m.findTeam(ctx, cs, in.Team)
					if err != nil {
						return "", err
					}
					teamID, where, back = t.ID, "团队「"+t.Name+"」", "本项目的提示词"
				}
				g, err := m.pass(ctx, convID, cs, gate{action: "reset_prompt", title: where + "的 " + string(r) + " 提示词恢复为" + back, reason: in.Reason,
					explicit: in.RequestedByUser || r == prompts.Commander, always: r == prompts.Commander})
				if err != nil {
					return declined(err)
				}
				gone, err := e.Reset(ctx, cs.project, teamID, r, author, in.Reason)
				if err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				m.done(cs, g, nil, "")
				if !gone {
					return where + "本来就没有自己的 " + string(r) + " 提示词。", nil
				}
				return "已恢复，" + where + "现在使用" + back + "。", nil
			}),
	}
}

func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "（无）"
	}
	return s
}

// promptErr strips the package prefix from a prompts validation error.
func promptErr(err error) error {
	if errors.Is(err, prompts.ErrInvalid) {
		return errors.New(strings.TrimPrefix(err.Error(), prompts.ErrInvalid.Error()+": "))
	}
	return err
}

// DefaultPromptEditor is the admin's defaults for every project (prompts.Manager).
type DefaultPromptEditor interface {
	Get(r prompts.Role) prompts.RoleConfig
	SetPart(ctx context.Context, r prompts.Role, match, text, author, reason string) (prompts.RoleConfig, error)
}

type getDefaultPromptInput struct {
	Role string `json:"role" jsonschema:"required,enum=commander,enum=leader,enum=member,enum=researcher"`
}

type setDefaultPromptInput struct {
	Role    string `json:"role" jsonschema:"required,enum=commander,enum=leader,enum=member,enum=researcher"`
	Variant string `json:"variant,omitempty" jsonschema_description:"Model pattern of a per-model variant, e.g. deepseek* (created if new). Empty: the default text used for every other model"`
	Text    string `json:"text" jsonschema:"required,description=The complete new template; start from get_default_prompt"`
	Reason  string `json:"reason" jsonschema:"required,description=Why; kept in the version history"`
}

type resetDefaultPromptInput struct {
	Role    string `json:"role" jsonschema:"required,enum=commander,enum=leader,enum=member,enum=researcher"`
	Variant string `json:"variant,omitempty" jsonschema:"description=Model pattern of the variant to delete. Empty: the default text goes back to the built-in template"`
	Reason  string `json:"reason" jsonschema:"required"`
}

var roleLabel = map[prompts.Role]string{prompts.Commander: "主智能体", prompts.Leader: "队长", prompts.Member: "队员", prompts.Researcher: "单智能体"}

// defaultPromptTools change the prompts every project starts from (管理 ›
// 提示词), including per-model variants. Admins' conversations only; every
// change waits for the user.
func (m *ChatManager) defaultPromptTools(convID string, cs *chatState) []tools.Tool {
	def, ok := m.r.prompts.(DefaultPromptEditor)
	if !ok {
		return nil
	}
	author := "commander:" + convID
	admin := func(ctx context.Context) error {
		if m.isAdmin == nil || !m.isAdmin(ctx, cs.userID) {
			return errors.New("所有项目的默认提示词只有管理员能改：这个对话的用户不是管理员")
		}
		return nil
	}
	return []tools.Tool{
		tools.NewFunc("get_default_prompt", "Show the default prompt every project starts from for a role (管理 › 提示词): the default text and the per-model variants.",
			func(ctx context.Context, _ tools.Env, in getDefaultPromptInput) (string, error) {
				if err := admin(ctx); err != nil {
					return "", err
				}
				r, err := roleOf(in.Role)
				if err != nil {
					return "", err
				}
				c := def.Get(r)
				out := map[string]any{"role": string(r), "default_text": c.Text, "variants": c.Variants,
					"note": "所有项目共用；项目或团队自己设置了提示词时，以它们为准。variants 按模型名匹配，匹配上的模型用它代替 default_text。"}
				if c.Text == "" {
					out["default_text"], out["builtin"] = prompts.Builtin(r), true
				}
				return tools.ToJSON(out), nil
			}),
		tools.NewFunc("set_default_prompt", "Change the default prompt of a role for ALL projects (管理 › 提示词): the default text, or one per-model variant (created if new). Always asks the user; kept in the version history.",
			func(ctx context.Context, _ tools.Env, in setDefaultPromptInput) (string, error) {
				if err := admin(ctx); err != nil {
					return "", err
				}
				r, err := roleOf(in.Role)
				if err != nil {
					return "", err
				}
				text := strings.TrimSpace(in.Text)
				if text == "" {
					return "", errors.New("text 不能为空；要删除变体或恢复内置模板请用 reset_default_prompt")
				}
				c, part, before := def.Get(r), "默认提示词", ""
				if v := strings.TrimSpace(in.Variant); v != "" {
					part = "按模型「" + v + "」匹配的版本"
					for _, x := range c.Variants {
						if strings.EqualFold(x.Match, v) {
							before = x.Text
						}
					}
				} else {
					before = c.Text
					if before == "" {
						before = prompts.Builtin(r)
					}
				}
				g, err := m.pass(ctx, convID, cs, gate{action: "set_default_prompt", title: "修改所有项目的" + roleLabel[r] + part,
					detail: "改为：\n" + text + "\n\n原来：\n" + clipText(orNone(before), 600), reason: in.Reason, explicit: true, always: true})
				if err != nil {
					return declined(err)
				}
				if _, err := def.SetPart(ctx, r, in.Variant, text, author, in.Reason); err != nil {
					m.done(cs, g, nil, promptErr(err).Error())
					return "", promptErr(err)
				}
				m.done(cs, g, nil, "")
				msg := "已修改所有项目的" + roleLabel[r] + part + "，之后开始的任务生效（设置了自己提示词的项目和团队不受影响）。"
				if unknown := prompts.Unknown(r, text); len(unknown) > 0 {
					msg += "注意：这些占位符这个角色用不上：{{" + strings.Join(unknown, "}}、{{") + "}}。"
				}
				return msg, nil
			}),
		tools.NewFunc("reset_default_prompt", "For ALL projects: delete one per-model variant, or put a role's default text back to the built-in template. Always asks the user.",
			func(ctx context.Context, _ tools.Env, in resetDefaultPromptInput) (string, error) {
				if err := admin(ctx); err != nil {
					return "", err
				}
				r, err := roleOf(in.Role)
				if err != nil {
					return "", err
				}
				title := "所有项目的" + roleLabel[r] + "默认提示词恢复为内置模板"
				if v := strings.TrimSpace(in.Variant); v != "" {
					title = "删除所有项目的" + roleLabel[r] + "提示词里按模型「" + v + "」匹配的版本"
				}
				g, err := m.pass(ctx, convID, cs, gate{action: "reset_default_prompt", title: title, reason: in.Reason, explicit: true, always: true})
				if err != nil {
					return declined(err)
				}
				if _, err := def.SetPart(ctx, r, in.Variant, "", author, in.Reason); err != nil {
					m.done(cs, g, nil, promptErr(err).Error())
					return "", promptErr(err)
				}
				m.done(cs, g, nil, "")
				return "已完成：" + title + "。", nil
			}),
	}
}
