package orchestrator

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// ---- action gate ----
//
// Actions the user explicitly asked for run directly. Actions the Commander
// takes on its own initiative, and destructive ones, wait for the user to
// approve them in the UI.

type gate struct {
	action   string
	title    string
	detail   string
	reason   string
	explicit bool // the user asked for exactly this
	always   bool // confirm even when asked (deletions)
}

type gateResult struct {
	id       string // approval ID ("" when no approval was needed)
	decision decision
}

// errNotApproved carries a message for the model when the user declines.
type errNotApproved struct{ msg string }

func (e errNotApproved) Error() string { return e.msg }

func (m *ChatManager) pass(ctx context.Context, convID string, cs *chatState, g gate) (gateResult, error) {
	if g.explicit && !g.always {
		return gateResult{}, nil
	}
	ap := &pendingApproval{conv: convID, ch: make(chan decision, 1)}
	id := newID()
	m.mu.Lock()
	m.approvals[id] = ap
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.approvals, id)
		m.mu.Unlock()
	}()

	rs, commander := cs.rs, cs.agent
	rs.emit("commander", 0, core.EvApprovalRequested, core.ApprovalRequestedPayload{
		ApprovalID: id, Action: g.action, Title: g.title, Detail: g.detail, Reason: g.reason, Initiative: !g.explicit,
	})
	commander.setStatus(core.AgentWaiting)
	defer commander.setStatus(core.AgentWorking)

	timer := time.NewTimer(approvalTimeout)
	defer timer.Stop()
	var d decision
	select {
	case d = <-ap.ch:
	case <-ctx.Done():
		rs.emit("commander", 0, core.EvApprovalResolved, core.ApprovalResolvedPayload{ApprovalID: id, Expired: true, Comment: "回复已停止"})
		return gateResult{}, ctx.Err()
	case <-timer.C:
		rs.emit("commander", 0, core.EvApprovalResolved, core.ApprovalResolvedPayload{ApprovalID: id, Expired: true, Comment: "超过 30 分钟未处理"})
		return gateResult{}, errNotApproved{"用户没有在 30 分钟内处理这个请求，视为不同意。"}
	}
	if !d.approved {
		rs.emit("commander", 0, core.EvApprovalResolved, core.ApprovalResolvedPayload{ApprovalID: id, Comment: d.comment, By: d.by})
		msg := "用户没有同意这个操作。"
		if d.comment != "" {
			msg += "用户的意见：" + d.comment
		}
		return gateResult{}, errNotApproved{msg}
	}
	return gateResult{id: id, decision: d}, nil
}

// done records the outcome of an approved action on its approval card.
func (m *ChatManager) done(cs *chatState, g gateResult, runIDs []string, failure string) {
	if g.id == "" {
		return
	}
	p := core.ApprovalResolvedPayload{ApprovalID: g.id, Approved: true, By: g.decision.by, Comment: g.decision.comment, RunIDs: runIDs}
	if len(runIDs) == 1 {
		p.RunID = runIDs[0]
	}
	if failure != "" {
		p.Comment = "执行失败：" + failure
	}
	cs.rs.emit("commander", 0, core.EvApprovalResolved, p)
}

// declined turns a gate refusal into a normal (non-error) tool result.
func declined(err error) (string, error) {
	var na errNotApproved
	if errors.As(err, &na) {
		return na.msg, nil
	}
	return "", err
}

// ---- helpers ----

func uuidV4() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// resolveSeat finds the endpoint for a model, so the user can name models
// without naming endpoints.
func (m *ChatManager) resolveSeat(name, endpoint, model string) (core.AgentConfig, error) {
	model, endpoint = strings.TrimSpace(model), strings.TrimSpace(endpoint)
	if model == "" {
		return core.AgentConfig{}, fmt.Errorf("%s: model is required", name)
	}
	if endpoint != "" {
		ep, ok := m.r.endpoints.Get(endpoint)
		if !ok {
			return core.AgentConfig{}, fmt.Errorf("%s: unknown endpoint %q; call list_models", name, endpoint)
		}
		return core.AgentConfig{Name: name, Endpoint: ep.ID, Model: model}, nil
	}
	var hits []string
	for _, ep := range m.endpointList() {
		for _, md := range ep.Models {
			if md.ID == model && ep.Available() {
				hits = append(hits, ep.ID)
			}
		}
	}
	switch len(hits) {
	case 1:
		return core.AgentConfig{Name: name, Endpoint: hits[0], Model: model}, nil
	case 0:
		return core.AgentConfig{}, fmt.Errorf("%s: model %q is not configured on any usable endpoint; call list_models", name, model)
	default:
		return core.AgentConfig{}, fmt.Errorf("%s: model %q exists on several endpoints (%s); pass endpoint", name, model, strings.Join(hits, ", "))
	}
}

func (m *ChatManager) endpointList() []config.Endpoint {
	if l, ok := m.r.endpoints.(interface{ List() []config.Endpoint }); ok {
		return l.List()
	}
	return nil
}

func (m *ChatManager) findTeam(ctx context.Context, cs *chatState, ref string) (core.Team, error) {
	teams, err := m.st.ListTeams(ctx, cs.project)
	if err != nil {
		return core.Team{}, err
	}
	ref = strings.TrimSpace(ref)
	for _, t := range teams {
		if t.Name == ref || t.ID == ref {
			return t, nil
		}
	}
	return core.Team{}, fmt.Errorf("no team named %q; call list_teams", ref)
}

func describeTeam(cfg core.TeamConfig) string {
	var b strings.Builder
	fmt.Fprintf(&b, "队长：%s（%s）", cfg.Leader.Name, cfg.Leader.Model)
	for _, mb := range cfg.Members {
		fmt.Fprintf(&b, "\n队员：%s（%s · %s）", mb.Name, mb.Model, core.DutyKindLabels[core.MemberDutyKind(mb)])
	}
	return b.String()
}

// ---- tool inputs ----

type seatInput struct {
	Name     string `json:"name" jsonschema:"required"`
	Model    string `json:"model" jsonschema:"required,description=Model ID from list_models"`
	Endpoint string `json:"endpoint,omitempty" jsonschema:"description=Endpoint ID; only needed when the model exists on several endpoints"`
	Duty     string `json:"duty,omitempty" jsonschema:"description=What this member is responsible for (goes into their system prompt)"`
	DutyKind string `json:"duty_kind,omitempty" jsonschema:"enum=research,enum=code,enum=test,enum=review,enum=analysis,enum=writing,enum=other,description=Members only: the kind of work (research / code / test / review / analysis / writing / other); their dossier record is kept under it"`
}

type createTeamInput struct {
	Name            string      `json:"name" jsonschema:"required"`
	Leader          seatInput   `json:"leader" jsonschema:"required"`
	Members         []seatInput `json:"members" jsonschema:"required,description=1-6 members"`
	RequestedByUser bool        `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for this action; false when it is your own idea (the user will then be asked to approve)"`
	Reason          string      `json:"reason,omitempty"`
}

type updateTeamInput struct {
	Team            string      `json:"team" jsonschema:"required,description=Current team name"`
	NewName         string      `json:"new_name,omitempty"`
	Leader          *seatInput  `json:"leader,omitempty" jsonschema:"description=Replace the leader"`
	Members         []seatInput `json:"members,omitempty" jsonschema:"description=Replace the whole member list"`
	RequestedByUser bool        `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for this action; false when it is your own idea (the user will then be asked to approve)"`
	Reason          string      `json:"reason,omitempty"`
}

type deleteTeamInput struct {
	Team   string `json:"team" jsonschema:"required"`
	Reason string `json:"reason,omitempty"`
}

type startRunInput struct {
	// Teams is required in the schema: models left it out (or wrote "team")
	// often enough that the first dispatch after create_team usually failed.
	Teams []string `json:"teams" jsonschema:"required" jsonschema_description:"Required. The team names as a list, even for one team: [\"界面组\"]. 1-4 teams. In review mode: the teams whose work is reviewed. In split mode pass [] and give each team's part in assignments"`
	// Team catches the singular spelling so the model is told the right field
	// instead of the field being silently dropped. Not in the schema.
	Team               string              `json:"team,omitempty" jsonschema:"-"`
	Mode               string              `json:"mode,omitempty" jsonschema:"enum=contest,enum=collab,enum=split,enum=review" jsonschema_description:"How several teams work together; the user chooses. contest = same question independently (default for several teams); collab = same question together, sharing boards and messages; split = each team takes a part (assignments); review = teams do the task, then reviewers challenge their reports, then they answer and revise"`
	Prompt             string              `json:"prompt" jsonschema:"required,description=The complete task. In split mode: the overall goal"`
	Assignments        []teamAssignment    `json:"assignments,omitempty" jsonschema:"description=split mode: the part each team takes"`
	Reviewers          []string            `json:"reviewers,omitempty" jsonschema:"description=review mode: the teams that challenge the reports"`
	Attachments        []string            `json:"attachments,omitempty" jsonschema:"description=IDs of files the user attached in this conversation (编号) to hand to the team(s); they are copied into each team's NAS"`
	Title              string              `json:"title" jsonschema:"required" jsonschema_description:"A short title for lists naming the topic: at most 16 Chinese characters or 8 English words, in the user's language, no instructions"`
	RequestedByUser    bool                `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for this action; false when it is your own idea (the user will then be asked to approve)"`
	Reason             string              `json:"reason,omitempty" jsonschema:"description=Why; shown to the user when approval is needed"`
	UseKB              *bool               `json:"use_knowledge_base,omitempty" jsonschema:"description=Whether the team(s) may search the knowledge base of earlier finished missions (default true)"`
	ContinueFrom       string              `json:"continue_from,omitempty" jsonschema_description:"run_id of an earlier team run this one builds on. Its shared folder (/nas) is copied in and its result is summarised for the team, so it carries on from that work instead of starting with nothing. Use it whenever the user asks a team to fix, change, extend or continue something a team made before. One team only."`
	FreshStart         bool                `json:"fresh_start,omitempty" jsonschema_description:"true: the team starts with an empty shared folder on purpose, although its last run left files"`
	Acceptance         []string            `json:"acceptance" jsonschema:"required" jsonschema_description:"Required. What done means: 1-8 conditions that together mean the task is done, each one checkable by looking at something concrete (a command that must succeed, a file that must exist, a fact that must be sourced). E.g. 'forge test passes with all tests green', 'the report cites the official announcement'. For open-ended work write learning goals and where to stop instead of invented results, e.g. 'at least 3 candidate approaches, each with a source', 'the main unknowns listed'. The report must answer each one with evidence, and the platform checks it."`
	AcceptanceFromUser bool                `json:"acceptance_from_user" jsonschema:"required" jsonschema_description:"true when the criteria are the user's own (said in this conversation, or approved by the user earlier); false when you drafted them. Drafted criteria are shown to the user to confirm before the work starts, even when the user asked for the dispatch."`
	AcceptanceWhy      string              `json:"acceptance_why,omitempty" jsonschema_description:"Required when you drafted the criteria: one or two sentences on why these criteria (and this budget) fit what the user asked. Shown to the user with them."`
	BudgetMinutes      int                 `json:"budget_minutes,omitempty" jsonschema_description:"How much time the work is worth, in minutes (at least 5, at most the platform's per-run time limit). The team is told and reminded to wrap up when it is spent, cutting scope rather than running over. Omit to use the platform's run limit."`
	PrivateBriefs      []privateBriefInput `json:"private_briefs,omitempty" jsonschema_description:"Only when the user gives material meant for one member alone (e.g. an exercise in pooling information): the member's name and the text. It goes into that member's instructions only; the leader and the other members do not see it. One team only."`
	NoteFields         []string            `json:"note_fields,omitempty" jsonschema_description:"Optional: up to 10 short field names the team's whiteboard notes fill in for this kind of work, so notes can be filtered and compared, e.g. company research: 主体, 登记号或指标, 来源类别, 时点; server operations: 主机, 服务, 改动前状态, 回滚方式; development: 文件, 函数, 测试. The user confirms them with the task. Omit for one-off questions."`
}

type resumeRunInput struct {
	RunID           string `json:"run_id" jsonschema:"required"`
	Note            string `json:"note,omitempty" jsonschema_description:"Extra instructions for the leader, e.g. what to fix or finish"`
	RequestedByUser bool   `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for this action; false when it is your own idea (the user will then be asked to approve)"`
	Reason          string `json:"reason,omitempty"`
}

type replaceMemberInput struct {
	RunID           string `json:"run_id" jsonschema:"required,description=The team run (in progress or ended)"`
	Member          string `json:"member" jsonschema:"required,description=The member's name in that team"`
	Model           string `json:"model" jsonschema:"required,description=The model that takes over the seat (see list_models)"`
	Endpoint        string `json:"endpoint,omitempty" jsonschema:"description=The model's endpoint; needed only when several endpoints offer the model"`
	Reason          string `json:"reason" jsonschema:"required,description=Why the member is replaced; the newcomer and the team are told"`
	Note            string `json:"note,omitempty" jsonschema:"description=For an ended run: extra instructions for the leader when the team carries on"`
	KeepTeam        bool   `json:"keep_team,omitempty" jsonschema:"description=true: replace the member only in this run and leave the team's configuration as it is (default: the team uses the new model from now on too)"`
	RequestedByUser bool   `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for this action; false when it is your own idea (the user will then be asked to approve)"`
}

type startSoloInput struct {
	Prompt             string   `json:"prompt" jsonschema:"required"`
	Title              string   `json:"title" jsonschema:"required" jsonschema_description:"A short title for lists naming the topic: at most 16 Chinese characters or 8 English words, in the user's language, no instructions"`
	Model              string   `json:"model" jsonschema:"required,description=Model ID from list_models"`
	Attachments        []string `json:"attachments,omitempty" jsonschema:"description=IDs of files the user attached in this conversation to hand to the agent"`
	Endpoint           string   `json:"endpoint,omitempty"`
	RequestedByUser    bool     `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for this action; false when it is your own idea (the user will then be asked to approve)"`
	Reason             string   `json:"reason,omitempty"`
	UseKB              *bool    `json:"use_knowledge_base,omitempty" jsonschema:"description=Whether the agent may search the knowledge base of earlier finished missions (default true)"`
	Acceptance         []string `json:"acceptance" jsonschema:"required" jsonschema_description:"Required. What done means: 1-8 conditions that together mean the task is done, each one checkable by looking at something concrete (a command that must succeed, a file that must exist, a fact that must be sourced). E.g. 'forge test passes with all tests green', 'the report cites the official announcement'. For open-ended work write learning goals and where to stop instead of invented results, e.g. 'at least 3 candidate approaches, each with a source', 'the main unknowns listed'. The report must answer each one with evidence, and the platform checks it."`
	AcceptanceFromUser bool     `json:"acceptance_from_user" jsonschema:"required" jsonschema_description:"true when the criteria are the user's own (said in this conversation, or approved by the user earlier); false when you drafted them. Drafted criteria are shown to the user to confirm before the work starts, even when the user asked for the dispatch."`
	AcceptanceWhy      string   `json:"acceptance_why,omitempty" jsonschema_description:"Required when you drafted the criteria: one or two sentences on why these criteria (and this budget) fit what the user asked. Shown to the user with them."`
	BudgetMinutes      int      `json:"budget_minutes,omitempty" jsonschema_description:"How much time the work is worth, in minutes (at least 5, at most the platform's per-run time limit). The team is told and reminded to wrap up when it is spent, cutting scope rather than running over. Omit to use the platform's run limit."`
}

type teamAssignment struct {
	Team   string `json:"team" jsonschema:"required"`
	Prompt string `json:"prompt" jsonschema:"required" jsonschema_description:"This team's part, as a complete task"`
}

type missionInput struct {
	MissionID string `json:"mission_id" jsonschema:"required"`
}

type whiteboardInput struct {
	RunID string `json:"run_id" jsonschema:"required"`
}

// newMission records a dispatch; the caller marks it dispatched once all
// its runs were started.
func (m *ChatManager) newMission(ctx context.Context, convID string, cs *chatState, title, label, kind, mode string, useKB *bool, goal missionGoal) (core.Mission, error) {
	use := useKB == nil || *useKB
	ms, err := m.st.CreateMission(ctx, store.NewMission{Title: title, Label: cleanTitle(label), Kind: kind, Mode: mode, ConversationID: convID, CreatedBy: cs.userID, UseKB: use, ProjectID: cs.project,
		Acceptance: goal.acceptance, AcceptanceBy: goal.by, BudgetMinutes: goal.budget, NoteFields: goal.noteFields})
	if err == nil && ms.Label == "" {
		m.LabelMissionsSoon()
	}
	return ms, err
}

func (m *ChatManager) dispatched(mission core.Mission) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := m.st.MarkMissionDispatched(ctx, mission.ID); err != nil {
		m.r.log.Error("mark mission dispatched", "mission", mission.ID, "err", err)
	}
}

type requestAuditInput struct {
	RunID           string `json:"run_id" jsonschema:"required"`
	Reason          string `json:"reason" jsonschema:"required,description=What makes the run doubtful"`
	Endpoint        string `json:"endpoint,omitempty"`
	Model           string `json:"model,omitempty"`
	RequestedByUser bool   `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for an audit"`
}

type cancelRunInput struct {
	RunID           string `json:"run_id" jsonschema:"required"`
	RequestedByUser bool   `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for this action; false when it is your own idea (the user will then be asked to approve)"`
	Reason          string `json:"reason,omitempty"`
}

type listRunsInput struct {
	Limit int `json:"limit,omitempty" jsonschema:"description=How many recent runs (default 10; max 30)"`
}

type runRefInput struct {
	RunID string `json:"run_id" jsonschema:"required"`
}

type answerTeamInput struct {
	AskID  string `json:"ask_id" jsonschema:"required" jsonschema_description:"The request's number, e.g. q22345"`
	Answer string `json:"answer" jsonschema:"required" jsonschema_description:"Your decision or answer, and what the leader should do now"`
}

type steerRunInput struct {
	RunID           string `json:"run_id" jsonschema:"required,description=要调整的那次执行"`
	Guidance        string `json:"guidance" jsonschema:"required,description=要告诉队长的调整：改方向、缩小或扩大范围、先做什么、别做什么"`
	Reason          string `json:"reason,omitempty" jsonschema:"description=为什么调整，用户会看到一句说明"`
	RequestedByUser bool   `json:"requested_by_user,omitempty" jsonschema:"description=用户明确要求了这次调整时设为 true；你自己想改的留 false，会先问用户"`
}

type waitRunsInput struct {
	RunIDs []string `json:"run_ids" jsonschema:"required"`
}

// ---- tools ----

func (m *ChatManager) commanderTools(convID string, cs *chatState) []tools.Tool {
	return []tools.Tool{
		tools.NewFunc("list_models", "List the usable models (by endpoint) with prices in USD per million tokens.",
			func(context.Context, tools.Env, struct{}) (string, error) {
				type mv struct {
					ID     string  `json:"id"`
					Input  float64 `json:"price_input"`
					Output float64 `json:"price_output"`
				}
				type ev struct {
					Endpoint string `json:"endpoint"`
					Name     string `json:"name"`
					Models   []mv   `json:"models"`
					Note     string `json:"note,omitempty"`
				}
				out := []ev{}
				for _, ep := range m.endpointList() {
					if !ep.Available() {
						continue
					}
					e := ev{Endpoint: ep.ID, Name: ep.Name, Models: []mv{}}
					if ep.Protocol == config.ProtoMock {
						e.Note = "offline mock for testing; does not really research"
					}
					for _, md := range ep.Models {
						e.Models = append(e.Models, mv{md.ID, md.Price.Input, md.Price.Output})
					}
					out = append(out, e)
				}
				return tools.ToJSON(map[string]any{"endpoints": out}), nil
			}),
		tools.NewFunc("list_teams", "List teams with each member's model and the plugins the team may use.",
			func(ctx context.Context, _ tools.Env, _ struct{}) (string, error) {
				teams, err := m.st.ListTeams(ctx, cs.project)
				if err != nil {
					return "", err
				}
				type seatView struct {
					Name     string `json:"name"`
					Model    string `json:"model"`
					DutyKind string `json:"duty_kind,omitempty"`
					Ready    bool   `json:"ready"`
				}
				type teamView struct {
					Name    string     `json:"name"`
					Leader  seatView   `json:"leader"`
					Members []seatView `json:"members"`
				}
				view := func(a core.AgentConfig) seatView {
					ep, ok := m.r.endpoints.Get(a.Endpoint)
					return seatView{a.Name, a.Model, "", ok && ep.Available()}
				}
				out := []json.RawMessage{}
				for _, t := range teams {
					tv := teamView{Name: t.Name, Leader: view(t.Config.Leader), Members: []seatView{}}
					for _, mb := range t.Config.Members {
						sv := view(mb)
						sv.DutyKind = string(core.MemberDutyKind(mb))
						tv.Members = append(tv.Members, sv)
					}
					b, err := withFacts(tv, m.r.describeTeam(t)) // the plugins it may use, …
					if err != nil {
						return "", err
					}
					out = append(out, b)
				}
				return tools.ToJSON(map[string]any{"teams": out}), nil
			}),
	}
}

// commanderTeamTools are the Commander's tools for teams and runs, given
// after the dossier's.
func (m *ChatManager) commanderTeamTools(convID string, cs *chatState) []tools.Tool {
	return []tools.Tool{
		tools.NewFunc("create_team", "Create a team (a leader and 1-6 members, each with a model and, for members, a duty_kind). Check get_dossier first and pick each seat by its record there.",
			func(ctx context.Context, _ tools.Env, in createTeamInput) (string, error) {
				return m.createTeam(ctx, convID, cs, in)
			}),
		tools.NewFunc("update_team", "Rename a team or replace its leader and/or member list.",
			func(ctx context.Context, _ tools.Env, in updateTeamInput) (string, error) {
				return m.updateTeam(ctx, convID, cs, in)
			}),
		tools.NewFunc("delete_team", "Delete a team. Always asks the user to confirm first. Past runs are kept.",
			func(ctx context.Context, _ tools.Env, in deleteTeamInput) (string, error) {
				t, err := m.findTeam(ctx, cs, in.Team)
				if err != nil {
					return "", err
				}
				g, err := m.pass(ctx, convID, cs, gate{action: "delete_team", title: "删除团队「" + t.Name + "」", detail: describeTeam(t.Config), reason: in.Reason, explicit: true, always: true})
				if err != nil {
					return declined(err)
				}
				if err := m.st.DeleteTeam(ctx, t.ID); err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				m.done(cs, g, nil, "")
				return "已删除团队「" + t.Name + "」。", nil
			}),
		tools.NewFunc("start_run",
			"Send one team on a task, or several teams in the mode the user chose: contest (same question independently), "+
				"collab (same question together), split (each team a part) or review (teams do the task, reviewers challenge, teams revise). "+
				"For work that runs (programs, web pages, games), say in the prompt what the result must do and how to check it; "+
				"when the user reports a problem, describe the symptom, what correct looks like and how to reproduce it, and let the team find the cause, "+
				"fix it and verify it by running it. Do not dictate code changes you have not run yourself. "+
				"Each run has its own directories: to build on an earlier run's files, set continue_from (its files are copied over) "+
				"instead of pointing the team at paths from that run. "+
				"Returns the mission ID and run IDs.",
			func(ctx context.Context, _ tools.Env, in startRunInput) (string, error) {
				return m.startRun(ctx, convID, cs, in)
			}),
		tools.NewFunc("start_solo_run", "Have a single agent (no team) work on a task with the given model.",
			func(ctx context.Context, _ tools.Env, in startSoloInput) (string, error) {
				seat, err := m.resolveSeat("单智能体", in.Endpoint, in.Model)
				if err != nil {
					return "", err
				}
				goal, err := m.goalOf(in.Acceptance, in.AcceptanceFromUser, in.AcceptanceWhy, in.BudgetMinutes)
				if err != nil {
					return "", err
				}
				g, err := m.pass(ctx, convID, cs, goal.gate(gate{action: "start_solo_run", title: "让单个智能体执行任务（" + seat.Model + "）", detail: in.Prompt, reason: in.Reason, explicit: in.RequestedByUser}))
				if err != nil {
					return declined(err)
				}
				prompt := withRequirement(in.Prompt, g.decision.comment)
				mission, err := m.newMission(ctx, convID, cs, prompt, in.Title, string(core.RunSolo), "", in.UseKB, goal)
				if err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				files, err := m.startFiles(ctx, convID, in.Attachments)
				if err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				run, err := m.r.Start(context.Background(), StartRequest{Prompt: prompt, Endpoint: seat.Endpoint, Model: seat.Model, UserID: cs.userID, Mission: &mission, Files: files})
				m.dispatched(mission)
				if err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				m.done(cs, g, []string{run.ID}, "")
				return tools.ToJSON(map[string]any{"run_id": run.ID, "mission_id": mission.ID, "status": "started", "use_knowledge_base": mission.UseKB}), nil
			}),
		tools.NewFunc("list_runs", "List recent runs (one per team per task) with their status.",
			func(ctx context.Context, _ tools.Env, in listRunsInput) (string, error) {
				n := in.Limit
				if n <= 0 {
					n = 10
				}
				runs, err := m.st.ListRuns(ctx, cs.project, min(n, 30))
				if err != nil {
					return "", err
				}
				type rv struct {
					RunID     string `json:"run_id"`
					Kind      string `json:"kind"`
					Team      string `json:"team,omitempty"`
					Status    string `json:"status"`
					Question  string `json:"question"`
					ContestID string `json:"contest_id,omitempty"`
					StartedAt string `json:"started_at"`
				}
				out := []rv{}
				for _, r := range runs {
					label := r.Label
					if label == "" {
						label = titleFrom(r.Prompt)
					}
					out = append(out, rv{r.ID, string(r.Kind), r.TeamName, string(r.Status), label, r.ContestID, r.CreatedAt.Format(time.RFC3339)})
				}
				return tools.ToJSON(map[string]any{"runs": out}), nil
			}),
		tools.NewFunc("answer_team",
			"Answer a team leader's request (请示, numbered q…). The leader is waiting; the answer reaches it while the run goes on. "+
				"Answer within what the user has already asked for; for anything beyond that (replacing members, deleting, spending, changing the scope or the acceptance criteria) ask the user first. "+
				"If you cannot decide, say so: the leader then goes on with its own judgement and notes it in the report.",
			func(_ context.Context, _ tools.Env, in answerTeamInput) (string, error) {
				if err := m.r.AnswerAsk(strings.TrimSpace(in.AskID), in.Answer); err != nil {
					return "", err
				}
				return "已答复，队长会在 wait_for_messages 里收到。", nil
			}),
		tools.NewFunc("steer_run",
			"Change what a running team is doing right now (重新掌舵) without stopping it: the guidance reaches the team leader at its next "+
				"wait_for_messages and the run carries on. Use it when the user changes direction, narrows or widens the scope, or says to do or stop something. "+
				"It returns immediately; the result arrives as a platform notice when the run ends.",
			func(ctx context.Context, _ tools.Env, in steerRunInput) (string, error) {
				guidance := strings.TrimSpace(in.Guidance)
				if guidance == "" {
					return "", errors.New("guidance must not be empty")
				}
				run, err := m.fileRun(ctx, cs, in.RunID)
				if err != nil {
					return "", err
				}
				if run.Status != core.RunRunning {
					return "这次执行已经结束了，改不了方向：要接着做用 resume_run，要重新派人用 start_run。", nil
				}
				g, err := m.pass(ctx, convID, cs, gate{action: "steer_run",
					title: fmt.Sprintf("调整「%s」的方向", run.TeamName), detail: guidance, reason: in.Reason, explicit: in.RequestedByUser})
				if err != nil {
					return declined(err)
				}
				note := withRequirement(guidance, g.decision.comment)
				if err := m.r.SteerRun(run.ID, note); err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				m.done(cs, g, []string{run.ID}, "")
				return tools.ToJSON(map[string]any{"run_id": run.ID, "status": "running",
					"note": "已经转给队长，它下一次 wait_for_messages 会收到；任务继续跑，结束时会有平台通知。"}), nil
			}),
		tools.NewFunc("get_run", "Get a run's status, milestone progress and (when finished) its report.",
			func(ctx context.Context, _ tools.Env, in runRefInput) (string, error) {
				return m.runSummary(ctx, in.RunID)
			}),
		tools.NewFunc("wait_for_runs",
			"Show how the given runs stand right now. This does NOT wait: teams work on their own, and when a run ends (or a leader asks "+
				"something) the platform tells this conversation. Never poll it in a loop — answer the user and go on with other work.",
			func(ctx context.Context, _ tools.Env, in waitRunsInput) (string, error) {
				return m.waitForRuns(ctx, cs, in)
			}),
		tools.NewFunc("wait_for_mission",
			"Show how a whole mission (all its teams and stages) stands right now. Like wait_for_runs this does NOT wait: the mission's end "+
				"comes as a platform notice. For a review mission the result is the revised reports.",
			func(ctx context.Context, _ tools.Env, in missionInput) (string, error) {
				return m.waitForMission(ctx, cs, in)
			}),
		tools.NewFunc("get_mission",
			"Show a mission's process: its runs (team, stage, status, task, report). Works while it is in progress.",
			func(ctx context.Context, _ tools.Env, in missionInput) (string, error) {
				return m.missionOverview(ctx, in.MissionID)
			}),
		tools.NewFunc("get_whiteboard",
			"Show a team run's whiteboard: its clues, inferences and open questions with authors, links and the leader's review status. "+
				"Works while the run is in progress.",
			func(ctx context.Context, _ tools.Env, in whiteboardInput) (string, error) {
				return m.whiteboard(ctx, in.RunID)
			}),
		m.r.kbSearchTool(kbCommander(convID, cs)),
		m.r.kbReadTool(kbCommander(convID, cs)),
		tools.NewFunc("resume_run",
			"Reopen a team run that has ended (out of turns or time, interrupted, stopped, or finished) so the same team carries on where it left off: "+
				"same files, whiteboard and milestones, and the members remember their work. Use it when the user wants a team to continue or finish a run, "+
				"rather than starting a new one. One-team runs only; for several teams start a new mission.",
			func(ctx context.Context, _ tools.Env, in resumeRunInput) (string, error) {
				run, err := m.fileRun(ctx, cs, in.RunID)
				if err != nil {
					return "", err
				}
				if run.Status == core.RunRunning {
					return "这次执行还在进行，不需要继续。", nil
				}
				label := run.Label
				if label == "" {
					label = titleFrom(run.Prompt)
				}
				g, err := m.pass(ctx, convID, cs, gate{action: "resume_run", title: fmt.Sprintf("让「%s」接着做：%s", run.TeamName, label), detail: in.Note, reason: in.Reason, explicit: in.RequestedByUser})
				if err != nil {
					return declined(err)
				}
				note := withRequirement(in.Note, g.decision.comment)
				res, err := m.r.Resume(context.Background(), ResumeRequest{RunID: run.ID, Note: note, By: "主智能体", UserID: cs.userID})
				if err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				m.done(cs, g, []string{res.ID}, "")
				return tools.ToJSON(map[string]any{"run_id": res.ID, "team": res.TeamName, "status": "running",
					"note": "团队接着做了；结束时会有平台通知，也可以用 wait_for_runs 等结果。"}), nil
			}),
		tools.NewFunc("replace_member",
			"Give a team member's seat in a run to another model, like replacing an employee: the newcomer takes over the duty with a handover "+
				"(the predecessor's reports and files and why it was replaced; not its memory), and the files, whiteboard and milestones stay. "+
				"In a run that is going, the member's current task is started again by the newcomer; an ended run carries on with it (no need for a new run). "+
				"The result says what was changed from and to.",
			func(ctx context.Context, _ tools.Env, in replaceMemberInput) (string, error) {
				run, err := m.fileRun(ctx, cs, in.RunID)
				if err != nil {
					return "", err
				}
				g, err := m.pass(ctx, convID, cs, gate{action: "replace_member", title: fmt.Sprintf("「%s」的%s换成 %s", run.TeamName, in.Member, in.Model),
					detail: in.Reason, reason: in.Reason, explicit: in.RequestedByUser})
				if err != nil {
					return declined(err)
				}
				res, err := m.r.Replace(context.Background(), ReplaceRequest{RunID: run.ID, Member: in.Member, Endpoint: in.Endpoint, Model: in.Model,
					Reason: in.Reason, Note: withRequirement(in.Note, g.decision.comment), AlsoTeam: !in.KeepTeam, By: "主智能体", UserID: cs.userID})
				if err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				m.done(cs, g, []string{res.Run.ID}, "")
				out := map[string]any{"run_id": res.Run.ID, "member": res.Member,
					"changed":      fmt.Sprintf("%s：%s/%s → %s/%s", res.Member, res.From.Endpoint, res.From.Model, res.To.Endpoint, res.To.Model),
					"team_updated": res.TeamUpdated}
				if res.Live {
					out["note"] = "执行还在进行：这名队员手上的任务由新模型从头再做；队长已收到通知。"
				} else {
					out["note"] = "执行已经接着做了，新队员带着交接材料上岗；结束时会有平台通知，也可以用 wait_for_runs 等结果。"
				}
				return tools.ToJSON(out), nil
			}),
		tools.NewFunc("request_audit",
			"Have the independent auditor review a finished run: it reads the whole record (messages, commands, files, members' confidential notes) and reports to the user directly, not to you. "+
				"Use it when a run's result is doubtful: claims that do not match the record, criteria claimed but not proven, blockers that were not resolved. "+
				"Your own idea needs the user's approval. Uses the project's auditor model unless one is given.",
			func(ctx context.Context, _ tools.Env, in requestAuditInput) (string, error) {
				run, err := m.st.GetRun(ctx, in.RunID)
				if err != nil {
					return "", fmt.Errorf("unknown run %q", in.RunID)
				}
				g, err := m.pass(ctx, convID, cs, gate{action: "request_audit", title: "请审计员审查：" + titleFrom(run.Prompt), detail: in.Reason, reason: in.Reason, explicit: in.RequestedByUser})
				if err != nil {
					return declined(err)
				}
				trigger := core.AuditCommander
				if in.RequestedByUser {
					trigger = core.AuditManual
				}
				reasons := []string{"主智能体提出：" + strings.TrimSpace(in.Reason)}
				audit, err := m.r.StartAudit(ctx, AuditRequest{TargetRunID: run.ID, Endpoint: in.Endpoint, Model: in.Model, Trigger: trigger, Reasons: reasons, UserID: cs.userID})
				if err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				m.done(cs, g, []string{audit.ID}, "")
				return tools.ToJSON(map[string]any{"audit_run_id": audit.ID,
					"note": "审计员开始审查了。它的报告直接给用户，显示在被审计任务的执行页和「审计」页。审计结束后你可以用 get_run 查看这次审计执行（audit_run_id）的结论；转述时照审计员的原意，不要改动它的判断和归属。"}), nil
			}),
		tools.NewFunc("cancel_run", "Stop a run that is in progress.",
			func(ctx context.Context, _ tools.Env, in cancelRunInput) (string, error) {
				run, err := m.st.GetRun(ctx, in.RunID)
				if err != nil {
					return "", fmt.Errorf("unknown run %q", in.RunID)
				}
				if run.Status != core.RunRunning {
					return "这个任务已经结束（" + string(run.Status) + "），不需要停止。", nil
				}
				g, err := m.pass(ctx, convID, cs, gate{action: "cancel_run", title: "停止任务：" + titleFrom(run.Prompt), reason: in.Reason, explicit: in.RequestedByUser})
				if err != nil {
					return declined(err)
				}
				ok := m.r.Cancel(run.ID)
				m.done(cs, g, []string{run.ID}, "")
				if !ok {
					return "这个任务已经不在运行。", nil
				}
				return "已停止。", nil
			}),
	}
}

func withRequirement(prompt, comment string) string {
	prompt = strings.TrimSpace(prompt)
	if comment != "" {
		// A comment given with an approval is a requirement for the work.
		prompt += "\n\n用户补充要求：" + comment
	}
	return prompt
}

func (m *ChatManager) buildTeam(name string, leader seatInput, members []seatInput) (core.TeamConfig, error) {
	cfg := core.TeamConfig{Topology: core.TopologyHierarchical}
	l, err := m.resolveSeat(leader.Name, leader.Endpoint, leader.Model)
	if err != nil {
		return cfg, err
	}
	l.Duty = strings.TrimSpace(leader.Duty)
	cfg.Leader = l
	for _, mb := range members {
		s, err := m.resolveSeat(mb.Name, mb.Endpoint, mb.Model)
		if err != nil {
			return cfg, err
		}
		s.Duty = strings.TrimSpace(mb.Duty)
		if k := strings.TrimSpace(mb.DutyKind); k != "" {
			dk, ok := core.ParseDutyKind(k)
			if !ok {
				return cfg, fmt.Errorf("%s 的 duty_kind %q 不是 research/code/test/review/analysis/writing/other 之一", mb.Name, k)
			}
			s.DutyKind = string(dk)
		}
		cfg.Members = append(cfg.Members, s)
	}
	if strings.TrimSpace(name) == "" {
		return cfg, errors.New("team name is required")
	}
	if err := prompts.CheckDuties(cfg); err != nil {
		return cfg, err
	}
	return cfg, ValidateTeam(cfg)
}

func (m *ChatManager) createTeam(ctx context.Context, convID string, cs *chatState, in createTeamInput) (string, error) {
	cfg, err := m.buildTeam(in.Name, in.Leader, in.Members)
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(in.Name)
	g, err := m.pass(ctx, convID, cs, gate{action: "create_team", title: "创建团队「" + name + "」", detail: describeTeam(cfg), reason: in.Reason, explicit: in.RequestedByUser})
	if err != nil {
		return declined(err)
	}
	t, err := m.st.CreateTeam(ctx, cs.project, name, cfg)
	if err != nil {
		m.done(cs, g, nil, err.Error())
		return "", fmt.Errorf("create team: %w", err)
	}
	m.done(cs, g, nil, "")
	m.recordDuties(ctx, convID, t, core.TeamConfig{}, in.Reason)
	return tools.ToJSON(map[string]any{"created": t.Name, "team": describeTeam(t.Config)}), nil
}

func (m *ChatManager) updateTeam(ctx context.Context, convID string, cs *chatState, in updateTeamInput) (string, error) {
	t, err := m.findTeam(ctx, cs, in.Team)
	if err != nil {
		return "", err
	}
	name := t.Name
	if strings.TrimSpace(in.NewName) != "" {
		name = strings.TrimSpace(in.NewName)
	}
	leader := seatInput{t.Config.Leader.Name, t.Config.Leader.Model, t.Config.Leader.Endpoint, t.Config.Leader.Duty, ""}
	if in.Leader != nil {
		leader = *in.Leader
	}
	var members []seatInput
	for _, mb := range t.Config.Members {
		members = append(members, seatInput{mb.Name, mb.Model, mb.Endpoint, mb.Duty, mb.DutyKind})
	}
	if in.Members != nil {
		members = in.Members
	}
	cfg, err := m.buildTeam(name, leader, members)
	if err != nil {
		return "", err
	}
	changes := teamChanges(t.Config, cfg)
	g, err := m.pass(ctx, convID, cs, gate{action: "update_team", title: "修改团队「" + t.Name + "」", detail: "改动：\n" + strings.Join(changes, "\n") + "\n\n修改后：\n" + describeTeam(cfg), reason: in.Reason, explicit: in.RequestedByUser})
	if err != nil {
		return declined(err)
	}
	updated, err := m.st.UpdateTeam(ctx, t.ID, name, cfg)
	if err != nil {
		m.done(cs, g, nil, err.Error())
		return "", fmt.Errorf("update team: %w", err)
	}
	m.done(cs, g, nil, "")
	m.recordDuties(ctx, convID, updated, t.Config, in.Reason)
	return tools.ToJSON(map[string]any{"updated": updated.Name, "changes": changes, "team": describeTeam(updated.Config),
		"note": "改动只影响之后开始的执行；进行中或要接着做的执行，换人用 replace_member。"}), nil
}

// teamChanges lists what an update changes, seat by seat, so nobody has to
// remember what the team looked like before.
func teamChanges(old, nw core.TeamConfig) []string {
	model := func(a core.AgentConfig) string { return a.Endpoint + "/" + a.Model }
	var out []string
	seat := func(label string, a, b core.AgentConfig) {
		if model(a) != model(b) {
			out = append(out, fmt.Sprintf("%s：%s → %s", label, model(a), model(b)))
		}
		if strings.TrimSpace(a.Duty) != strings.TrimSpace(b.Duty) {
			out = append(out, label+"：职责改了")
		}
	}
	if old.Leader.Name != nw.Leader.Name {
		out = append(out, fmt.Sprintf("队长：%s → %s", old.Leader.Name, nw.Leader.Name))
	}
	seat("队长「"+nw.Leader.Name+"」", old.Leader, nw.Leader)
	before := map[string]core.AgentConfig{}
	for _, a := range old.Members {
		before[a.Name] = a
	}
	for _, b := range nw.Members {
		a, ok := before[b.Name]
		if !ok {
			out = append(out, fmt.Sprintf("新增队员「%s」（%s）", b.Name, model(b)))
			continue
		}
		delete(before, b.Name)
		seat("队员「"+b.Name+"」", a, b)
	}
	for _, a := range old.Members {
		if _, gone := before[a.Name]; gone {
			out = append(out, fmt.Sprintf("移除队员「%s」（%s）", a.Name, model(a)))
		}
	}
	if len(out) == 0 {
		out = append(out, "没有变化：成员、模型和职责都和原来一样")
	}
	return out
}

var modeLabel = map[string]string{
	core.ModeContest: "同题竞赛", core.ModeCollab: "协作", core.ModeSplit: "分工", core.ModeReview: "挑错",
}

func (m *ChatManager) startRun(ctx context.Context, convID string, cs *chatState, in startRunInput) (string, error) {
	if strings.TrimSpace(in.Prompt) == "" {
		return "", errors.New("prompt must not be empty")
	}
	find := func(names []string) ([]core.Team, error) {
		var out []core.Team
		for _, n := range names { // keep the user's order
			t, err := m.findTeam(ctx, cs, n)
			if err != nil {
				return nil, err
			}
			if !slices.ContainsFunc(out, func(x core.Team) bool { return x.ID == t.ID }) {
				out = append(out, t)
			}
		}
		return out, nil
	}
	mode := strings.TrimSpace(in.Mode)
	if len(in.Teams) == 0 && strings.TrimSpace(in.Team) != "" {
		return "", fmt.Errorf(`the field is "teams", a list (even for one team): "teams": [%q]`, strings.TrimSpace(in.Team))
	}
	prompts := map[string]string{} // team ID → its question (split)
	var teams, reviewers []core.Team
	var err error
	switch mode {
	case core.ModeSplit:
		if len(in.Assignments) < 2 {
			return "", errors.New("split mode needs assignments for at least 2 teams")
		}
		for _, a := range in.Assignments {
			t, err := m.findTeam(ctx, cs, a.Team)
			if err != nil {
				return "", err
			}
			if _, dup := prompts[t.ID]; dup {
				return "", fmt.Errorf("team %q has two assignments", t.Name)
			}
			if strings.TrimSpace(a.Prompt) == "" {
				return "", fmt.Errorf("assignment for %q is empty", t.Name)
			}
			prompts[t.ID] = strings.TrimSpace(a.Prompt)
			teams = append(teams, t)
		}
	case core.ModeReview:
		if teams, err = find(in.Teams); err != nil {
			return "", err
		}
		if reviewers, err = find(in.Reviewers); err != nil {
			return "", err
		}
		if len(teams) == 0 || len(reviewers) == 0 {
			return "", errors.New("review mode needs teams (reviewed) and reviewers")
		}
		for _, r := range reviewers {
			if slices.ContainsFunc(teams, func(x core.Team) bool { return x.ID == r.ID }) {
				return "", fmt.Errorf("team %q cannot review itself", r.Name)
			}
		}
	case "", core.ModeContest, core.ModeCollab:
		if teams, err = find(in.Teams); err != nil {
			return "", err
		}
		if len(teams) == 0 {
			return "", errors.New(`teams must not be empty: give the team names as a list, even for one team, e.g. "teams": ["界面组"] (list_teams shows the names)`)
		}
		switch {
		case len(teams) == 1 && mode != "":
			return "", fmt.Errorf("%s mode needs at least 2 teams", modeLabel[mode])
		case len(teams) > 1 && mode == "":
			mode = core.ModeContest
		}
	default:
		return "", fmt.Errorf("unknown mode %q", mode)
	}
	if len(teams)+len(reviewers) > 6 {
		return "", errors.New("at most 6 teams per mission")
	}
	// Carrying on from an earlier run: its files come along, and the team
	// is told what that run did and left open.
	var prev *core.Run
	if from := strings.TrimSpace(in.ContinueFrom); from != "" {
		if mode != "" || len(teams) != 1 {
			return "", errors.New("continue_from works with one team only")
		}
		run, err := m.fileRun(ctx, cs, from)
		if err != nil {
			return "", err
		}
		if run.Kind != core.RunTeam {
			return "", errors.New("continue_from must be a team run")
		}
		if run.Status == core.RunRunning {
			return "", errors.New("that run is still in progress: wait for it, or cancel it first")
		}
		prev = &run
	}
	// A new run starts with an empty shared folder. When the team's last run
	// left files and the task points at paths, the team would look for files
	// that are not there (and might recreate them).
	var earlier *core.Run
	if prev == nil && !in.FreshStart && len(teams) == 1 && mode == "" {
		earlier = m.lastRunWithFiles(ctx, cs, teams[0].ID)
		if earlier != nil && mentionsSharedPaths(in.Prompt) {
			return "", fmt.Errorf("「%s」上一次执行（run_id %s）留下了文件，但新执行的共享目录是空的，任务里写的 /nas 或 $NAS 路径在新执行里找不到。"+
				"要在那些文件上接着做：用 continue_from=%s（文件会复制过来），或用 resume_run / replace_member 接着那次执行做；确实要从空目录开始，设 fresh_start=true",
				teams[0].Name, earlier.ID, earlier.ID)
		}
	}

	var ns []string
	for _, t := range teams {
		ns = append(ns, "「"+t.Name+"」")
	}
	title := "派出团队" + ns[0]
	if prev != nil {
		title += "，接着上一次的成果做"
	}
	goal, err := m.goalOf(in.Acceptance, in.AcceptanceFromUser, in.AcceptanceWhy, in.BudgetMinutes)
	if err == nil {
		goal.noteFields, err = cleanNoteFields(in.NoteFields)
	}
	if err != nil {
		return "", err
	}
	detail := strings.TrimSpace(in.Prompt)
	briefs, err := privateBriefs(in.PrivateBriefs, teams)
	if err != nil {
		return "", err
	}
	detail += briefsDetail(in.PrivateBriefs)
	switch mode {
	case core.ModeContest:
		title = fmt.Sprintf("让 %d 个团队同题竞赛：%s", len(teams), strings.Join(ns, "、"))
	case core.ModeCollab:
		title = fmt.Sprintf("让 %d 个团队协作：%s", len(teams), strings.Join(ns, "、"))
	case core.ModeSplit:
		title = fmt.Sprintf("让 %d 个团队分工：%s", len(teams), strings.Join(ns, "、"))
		for _, t := range teams {
			detail += "\n\n【" + t.Name + "】" + prompts[t.ID]
		}
	case core.ModeReview:
		var rs []string
		for _, t := range reviewers {
			rs = append(rs, "「"+t.Name+"」")
		}
		title = fmt.Sprintf("挑错：%s 执行，%s 核查", strings.Join(ns, "、"), strings.Join(rs, "、"))
	}
	g, err := m.pass(ctx, convID, cs, goal.gate(gate{action: "start_run", title: title, detail: detail, reason: in.Reason, explicit: in.RequestedByUser}))
	if err != nil {
		return declined(err)
	}
	prompt := withRequirement(in.Prompt, g.decision.comment)
	kind := string(core.RunTeam)
	if len(teams)+len(reviewers) > 1 {
		kind = "contest" // several teams; Mode says how they work together
	}
	mission, err := m.newMission(ctx, convID, cs, prompt, in.Title, kind, mode, in.UseKB, goal)
	if err != nil {
		m.done(cs, g, nil, err.Error())
		return "", err
	}
	files, err := m.startFiles(ctx, convID, in.Attachments)
	if err != nil {
		m.done(cs, g, nil, err.Error())
		m.dispatched(mission)
		return "", err
	}
	type started struct {
		Team  string `json:"team"`
		RunID string `json:"run_id,omitempty"`
		Error string `json:"error,omitempty"`
	}
	var out []started
	var ids []string
	res := map[string]any{"mission_id": mission.ID, "use_knowledge_base": mission.UseKB}
	if mode != "" {
		res["mode"] = mode
	}

	if mode == core.ModeReview {
		runs, err := m.r.StartReview(context.Background(), ReviewRequest{Mission: &mission, Prompt: prompt, Targets: teams, Reviewers: reviewers, UserID: cs.userID, Files: files})
		if err != nil {
			m.done(cs, g, nil, err.Error())
			return "", err
		}
		for _, run := range runs {
			ids = append(ids, run.ID)
			out = append(out, started{Team: run.TeamName, RunID: run.ID})
		}
		res["note"] = "被核查的团队先完成任务；完成后核查团队会自动开始质疑，之后被核查团队回应并修订报告。用 wait_for_mission 等待最终结论。"
	} else {
		defer m.dispatched(mission)
		contest := ""
		if mode == core.ModeContest {
			contest = mission.ID
		}
		for i := range teams {
			p := prompt
			if q, ok := prompts[teams[i].ID]; ok {
				p = withRequirement(q, g.decision.comment)
			}
			req := StartRequest{Prompt: p, Team: &teams[i], UserID: cs.userID, ContestID: contest, Mission: &mission, Files: files, PrivateBriefs: briefs}
			if prev != nil {
				req.Prompt = m.continueNote(ctx, *prev) + "\n\n本次任务：\n" + p
				req.ContinueFrom = prev.ID
				res["continued_from"] = prev.ID
			}
			run, err := m.r.Start(context.Background(), req)
			if err != nil {
				out = append(out, started{Team: teams[i].Name, Error: err.Error()})
				continue
			}
			ids = append(ids, run.ID)
			out = append(out, started{Team: teams[i].Name, RunID: run.ID})
		}
		if contest != "" {
			res["contest_id"] = contest
		}
		if len(teams) > 1 {
			res["note"] = "用 wait_for_mission 等待整个任务的结果。"
		}
	}
	failure := ""
	if len(ids) == 0 {
		failure = "没有团队能够开始"
	}
	m.done(cs, g, ids, failure)
	res["runs"] = out
	if earlier != nil {
		res["hint"] = fmt.Sprintf("这个团队上一次执行（run_id %s）留下了文件，这次新执行的共享目录是空的。如果本来要在那些文件上接着做，"+
			"应该用 continue_from=%s，或用 resume_run / replace_member 接着那次执行做。", earlier.ID, earlier.ID)
	}
	if g.decision.comment != "" {
		res["user_requirement_added_to_task"] = g.decision.comment
	}
	return tools.ToJSON(res), nil
}

// waitForMission waits for a whole mission and returns its results only:
// the revised reports of a review mission, every team's report otherwise.
// get_mission shows the process.
func (m *ChatManager) waitForMission(ctx context.Context, cs *chatState, in missionInput) (string, error) {
	// 同 wait_for_runs：只做快照，不等待（等待会把整段对话卡住）。
	_ = cs
	ms, err := m.st.GetMission(ctx, in.MissionID)
	if err != nil {
		return "", fmt.Errorf("unknown mission %q", in.MissionID)
	}
	runs, err := m.st.ListMissionRuns(ctx, in.MissionID)
	if err != nil {
		return "", err
	}
	if ms.FinishedAt != nil {
		m.heard.Store(ms.ID, time.Now())
	}
	var parts []string
	for _, run := range runs {
		if ms.Mode == core.ModeReview && run.Stage != core.StageResponse && ms.FinishedAt != nil && hasStage(runs, core.StageResponse) {
			continue // the process; the responses are the result
		}
		s, err := m.runSummary(ctx, run.ID)
		if err != nil {
			return "", err
		}
		if run.Stage != "" {
			// A stage's task text holds the earlier stages (the process);
			// the result is about the mission's question.
			var v map[string]any
			if json.Unmarshal([]byte(s), &v) == nil {
				v["question"] = ms.Title
				v["stage"] = run.Stage
				s = tools.ToJSON(v)
			}
		}
		parts = append(parts, s)
	}
	state := "finished"
	if ms.FinishedAt == nil {
		state = "running; results so far"
	}
	out := fmt.Sprintf(`{"mission_id":%q,"mode":%q,"state":%q,"results":[%s]}`, ms.ID, ms.Mode, state, strings.Join(parts, ",\n"))
	if ms.FinishedAt == nil {
		out += "\n\n（任务还在跑。不要留着等、也不要反复轮询：结束或队长请示时平台会通知你；" +
			"现在先回用户、办别的事，要看过程用 get_mission，要改方向用 steer_run。）"
	}
	return out, nil
}

// startFiles loads the attachments the Commander hands to a run; they must
// come from this conversation.
func (m *ChatManager) startFiles(ctx context.Context, convID string, ids []string) ([]StartFile, error) {
	atts, err := m.loadAttachments(ctx, convID, ids, false)
	if err != nil {
		return nil, err
	}
	files := make([]StartFile, 0, len(atts))
	for _, a := range atts {
		files = append(files, StartFile{Name: a.Name, Info: attachmentInfo(a.Attachment), Text: a.Text, Kind: a.Kind, Data: a.Data})
	}
	return files, nil
}

func hasStage(runs []core.Run, stage string) bool {
	return slices.ContainsFunc(runs, func(r core.Run) bool { return r.Stage == stage })
}

// missionOverview shows a mission's runs (the process): which team did
// what, in which stage, and how it went.
func (m *ChatManager) missionOverview(ctx context.Context, missionID string) (string, error) {
	ms, err := m.st.GetMission(ctx, missionID)
	if err != nil {
		return "", fmt.Errorf("unknown mission %q", missionID)
	}
	runs, err := m.st.ListMissionRuns(ctx, missionID)
	if err != nil {
		return "", err
	}
	type rv struct {
		RunID  string `json:"run_id"`
		Team   string `json:"team"`
		Stage  string `json:"stage,omitempty"`
		Status string `json:"status"`
		Task   string `json:"task"`
		Report string `json:"report,omitempty"`
	}
	out := []rv{}
	for _, r := range runs {
		out = append(out, rv{r.ID, r.TeamName, r.Stage, string(r.Status), clipLine(r.Prompt, 300), r.FinalText})
	}
	return tools.ToJSON(map[string]any{"mission_id": ms.ID, "title": taskTitle(ms), "mode": ms.Mode, "finished": ms.FinishedAt != nil, "runs": out,
		"note": "get_whiteboard(run_id) shows a run's board; messages between teams are in each run's timeline in the web UI"}), nil
}

func taskTitle(ms core.Mission) string {
	if ms.Label != "" {
		return ms.Label
	}
	return titleFrom(ms.Title)
}

func (m *ChatManager) waitForRuns(ctx context.Context, cs *chatState, in waitRunsInput) (string, error) {
	if len(in.RunIDs) == 0 {
		return "", errors.New("run_ids must not be empty")
	}
	// 只做快照，绝不阻塞：任务在后台跑，结束和队长请示会以平台通知进来。
	// （这里曾经可以按 timeout_seconds 等待，模型总会传一个很大的值，
	// 结果主智能体整个对话卡在那里，所以把等待能力去掉了。）
	_ = cs
	var parts []string
	running := 0
	for _, id := range in.RunIDs {
		s, err := m.runSummary(ctx, id)
		if err != nil {
			return "", err
		}
		parts = append(parts, s)
		if run, err := m.st.GetRun(ctx, id); err == nil {
			if run.Status == core.RunRunning {
				running++
			} else if run.MissionID != "" {
				m.heardEnd(ctx, run.MissionID)
			}
		}
	}
	out := "[" + strings.Join(parts, ",\n") + "]"
	if running > 0 {
		out += fmt.Sprintf("\n\n（其中 %d 个还在跑。不要留着等、也不要反复轮询：结束或队长请示时平台会通知你。"+
			"现在先回用户、办别的事；要改方向可以用 steer_run。）", running)
	}
	return out, nil
}

func (m *ChatManager) runSummary(ctx context.Context, runID string) (string, error) {
	run, err := m.st.GetRun(ctx, runID)
	if err != nil {
		return "", fmt.Errorf("unknown run %q", runID)
	}
	ms, err := m.st.ListRunMilestones(ctx, runID)
	if err != nil {
		return "", err
	}
	srcs, err := m.st.ListRunSources(ctx, runID)
	if err != nil {
		return "", err
	}
	byID := map[string]core.Source{}
	for _, s := range srcs {
		byID[s.ID] = s
	}
	type src struct {
		Title string `json:"title"`
		URL   string `json:"url"`
	}
	type finding struct {
		Text    string `json:"text"`
		Sources []src  `json:"sources"`
		// How the team knows it and what the platform found checking it.
		Basis      string   `json:"basis,omitempty"`
		Assumption string   `json:"assumption,omitempty"`
		Negative   bool     `json:"negative,omitempty"`
		Tried      string   `json:"tried,omitempty"`
		Evidence   []string `json:"evidence,omitempty"`
		Problems   []string `json:"problems_found_by_platform,omitempty"`
	}
	out := map[string]any{"run_id": run.ID, "status": run.Status, "team": run.TeamName, "question": run.Prompt}
	if run.ContestID != "" {
		out["contest_id"] = run.ContestID
	}
	if run.Error != "" {
		out["error"] = run.Error
	}
	claimed, evidenced := 0, 0
	type msView struct {
		ID        string `json:"id"`
		Title     string `json:"title"`
		Status    string `json:"status"`
		Evidenced bool   `json:"evidenced"`
	}
	var mv []msView
	for _, x := range ms {
		if x.Claimed {
			claimed++
		}
		if x.Evidenced {
			evidenced++
		}
		mv = append(mv, msView{x.ID, x.Title, string(x.Status), x.Evidenced})
	}
	out["milestones"] = mv
	out["progress"] = fmt.Sprintf("声称完成 %d/%d，有证据 %d/%d", claimed, len(ms), evidenced, len(ms))
	out["cost_usd"] = run.CostUSD
	if run.Report != nil {
		var fs []finding
		for _, f := range run.Report.Findings {
			ff := finding{Text: f.Text, Sources: []src{}, Basis: f.Basis, Assumption: f.Assumption, Negative: f.Negative, Tried: f.Tried,
				Evidence: append(append(append([]string{}, f.NoteRefs...), f.Commands...), f.Files...), Problems: f.Problems}
			for _, id := range f.SourceIDs {
				if s, ok := byID[id]; ok {
					ff.Sources = append(ff.Sources, src{s.Title, s.URL})
				}
			}
			fs = append(fs, ff)
		}
		rep := map[string]any{
			"summary": run.Report.Summary, "findings": fs, "dissent": run.Report.Dissent,
			"open_questions": run.Report.OpenQuestions, "confidence": run.Report.Confidence,
		}
		if len(run.Report.NextSteps) > 0 {
			rep["next_steps_for_the_user"] = run.Report.NextSteps
		}
		// What the platform checked and recorded, not what the leader wrote:
		// a Commander waiting with wait_for_runs gets no mission notice, so
		// this is the only place it learns them.
		if len(run.Report.Criteria) > 0 {
			rep["criteria_checked_by_platform"] = strings.TrimSpace(criteriaSummary(run.Report.Criteria))
		}
		if len(run.Report.Blockers) > 0 {
			rep["blockers_reported_by_members"] = run.Report.Blockers
		}
		out["report"] = rep
	} else if run.FinalText != "" {
		out["final_text"] = run.FinalText
	}
	return tools.ToJSON(out), nil
}

// whiteboard renders a run's whiteboard for the Commander.
func (m *ChatManager) whiteboard(ctx context.Context, runID string) (string, error) {
	run, err := m.st.GetRun(ctx, runID)
	if err != nil {
		return "", fmt.Errorf("unknown run %q", runID)
	}
	notes, err := m.st.ListRunNotes(ctx, runID)
	if err != nil {
		return "", err
	}
	names := AgentNames(run)
	refs := map[string]string{}
	for _, n := range notes {
		refs[n.ID] = n.Ref
	}
	out := make([]map[string]any, 0, len(notes))
	for _, n := range notes {
		v := map[string]any{"ref": n.Ref, "kind": n.Kind, "status": n.Status, "author": names[n.Author], "content": n.Content}
		if len(n.BasedOn) > 0 {
			var b []string
			for _, id := range n.BasedOn {
				b = append(b, refs[id])
			}
			v["based_on"] = b
		}
		if n.ReviewNote != "" {
			v["review_comment"] = n.ReviewNote
		}
		if len(n.SourceIDs) > 0 {
			v["sources"] = len(n.SourceIDs)
		}
		out = append(out, v)
	}
	res := map[string]any{"run_id": run.ID, "team": run.TeamName, "status": run.Status, "notes": out}
	if len(out) == 0 {
		res["note"] = "白板上还没有内容"
	}
	return tools.ToJSON(res), nil
}

// AgentNames maps a run's agent IDs to display names.
func AgentNames(run core.Run) map[string]string {
	names := map[string]string{"researcher": "单智能体"}
	if run.Team != nil {
		names["leader"] = run.Team.Leader.Name
		for i, mb := range run.Team.Members {
			names[fmt.Sprintf("member-%d", i+1)] = mb.Name
		}
	}
	for id, n := range names {
		if strings.TrimSpace(n) == "" {
			names[id] = id
		}
	}
	return names
}

// lastRunWithFiles returns the team's most recent ended run that left files
// in its shared folder, if any.
func (m *ChatManager) lastRunWithFiles(ctx context.Context, cs *chatState, teamID string) *core.Run {
	if m.r.files == nil {
		return nil
	}
	runs, err := m.st.ListRuns(ctx, cs.project, 50)
	if err != nil {
		return nil
	}
	var last *core.Run
	for i := range runs {
		r := runs[i]
		if r.TeamID != teamID || r.Kind != core.RunTeam || r.Status == core.RunRunning {
			continue
		}
		if last == nil || r.CreatedAt.After(last.CreatedAt) {
			last = &runs[i]
		}
	}
	if last == nil {
		return nil
	}
	es, err := m.r.files.Tree(ctx, last.ID)
	if err != nil {
		return nil
	}
	for _, e := range es {
		if !e.Dir && strings.HasPrefix(e.Path, "nas/") {
			return last
		}
	}
	return nil
}

// sharedPath: a task that refers to files in the shared folder.
var sharedPath = regexp.MustCompile(`(^|[^\w])(/nas/|\$NAS/|\$NAS\b)`)

func mentionsSharedPaths(prompt string) bool { return sharedPath.MatchString(prompt) }
