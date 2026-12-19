// Package orchestrator runs agents: a single researcher ("solo" runs) or a
// hierarchical team (leader + members) sharing a blackboard.
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// Store is the persistence the runner needs.
type Store interface {
	CreateRun(ctx context.Context, n store.NewRun) (core.Run, error)
	FinishRun(ctx context.Context, id string, p core.RunFinishedPayload) error
	SetRunReport(ctx context.Context, id string, rep core.TeamReport) error
	AppendEvent(ctx context.Context, ev *core.Event) error
	CountRunSources(ctx context.Context, runID string, ids []string) (int, error)
	InsertNote(ctx context.Context, n core.Note) (core.Note, error)
	ListRunNotes(ctx context.Context, runID string) ([]core.Note, error)
	ListRunSources(ctx context.Context, runID string) ([]core.Source, error)
	MarkMissionDispatched(ctx context.Context, id string) (bool, error)
	ReplaceMilestones(ctx context.Context, runID string, ms []core.Milestone) error
	UpdateMilestone(ctx context.Context, runID string, m core.Milestone) error
	ReviewNote(ctx context.Context, runID, noteID string, status core.NoteStatus, comment, by string) (core.Note, error)
	SetNoteSupersededBy(ctx context.Context, runID, noteID, by string) (core.Note, error)
	InsertMemo(ctx context.Context, m core.Memo) (core.Memo, error)
	ListArchivedNotes(ctx context.Context, project string, limit int) ([]core.KBEntry, error)
	CreateMission(ctx context.Context, n store.NewMission) (core.Mission, error)
	FinishMissionIfDone(ctx context.Context, id string) (bool, error)
	ListArchivedTeamRuns(ctx context.Context, project string) ([]core.ArchivedRun, error)
}

// Endpoints resolves model endpoints and limits concurrency per endpoint.
type Endpoints interface {
	Get(id string) (config.Endpoint, bool)
	Acquire(ctx context.Context, id string) (release func(), err error)
}

// ToolSource builds the research tools (web_search, web_fetch) for one run
// from the current admin settings, with the snapshot the run records.
type ToolSource interface {
	Research() (toolcfg.Kit, error)
}

// SessionFactory builds a model session; swappable in tests.
type SessionFactory func(ep config.Endpoint, cfg provider.SessionConfig) (provider.Session, error)

type Runner struct {
	store      Store
	bus        *eventbus.Bus
	endpoints  Endpoints
	baseTools  []tools.Tool // fixed research tools when no ToolSource is set (tests)
	toolSource ToolSource
	sandbox    SandboxService
	// missionDone is told when every run of a mission has ended.
	missionDone func(missionID string)
	// restartPolicy: see Options.RestartPolicy. onHeld is told when a start
	// holds an interrupted run for a person instead of resuming it.
	restartPolicy func() (mode string, within time.Duration)
	onHeld        func(run core.Run, reason string)
	// onDrift is told when a run's milestone looks like a problem: the team
	// says it is blocked, or calls something done without evidence. The
	// Commander can then look for a drifting course and steer.
	onDrift func(runID string, m core.Milestone)
	// asks: leaders' open requests to the Commander; onAsk tells the
	// conversation one arrived (nil: no Commander to ask).
	asks       askBoard
	onAsk      func(convID string)
	files      RunFileStore // a run's files for people and the Commander; nil without a sandbox service
	prompts    PromptSource
	remote     RemoteService
	plugins    PluginService
	approvals  runApprovals // plugin calls waiting for a person
	vault      VaultService
	mods       *module.Registry
	traits     traitTable
	layers     PromptLayers
	maxTurns   int
	runTimeout time.Duration
	// limits reads the web-editable limits when a run starts; nil: use
	// maxTurns / runTimeout above.
	limits func() (maxTurns, leaderMaxTurns int, timeout time.Duration)
	// turnsUnlimited: see Options.TurnsUnlimited.
	turnsUnlimited func() bool
	newSess        SessionFactory
	log            *slog.Logger

	baseCtx context.Context // lives as long as the runner
	stop    context.CancelCauseFunc
	mu      sync.Mutex
	cancels map[string]context.CancelCauseFunc
	pauses  map[string]string     // why a run was paused, until finish records it
	hubs    map[string]*hub       // multi-team missions by ID
	live    map[string]*teamRun   // team runs in progress, for replacing members
	solos   map[string]*soloInbox // solo runs' message channels, by run ID
	// resumeForWake reopens a paused run that a steer wakes; nil means
	// Runner.Resume (the same path as POST /api/runs/{id}/resume). Tests
	// replace it to observe the resume without running a whole task.
	resumeForWake func(ctx context.Context, req ResumeRequest) (core.Run, error)
	wg            sync.WaitGroup
}

// pauseReasonStore is implemented by stores that can record why a run was
// paused; a store without it still pauses, just without the recorded reason.
type pauseReasonStore interface {
	SetRunPauseReason(ctx context.Context, id, reason string) error
}

var errCancelledByUser = errors.New("cancelled by user")

// errServerShutdown stops runs because this process is going away (a deploy,
// a restart), not because anyone wanted them stopped. Such a run is left
// "running" in the store, exactly like one a crash cut off, so the next start
// recovers both the same way. A power cut and the off switch are different
// things; here nobody pressed the switch for this run.
var errServerShutdown = errors.New("server shutting down")

// errPausedByUser stops a run without ending it: the record says "paused" and
// the run can carry on later with its context, notes and files.
var errPausedByUser = errors.New("paused by user")

type Options struct {
	Store     Store
	Bus       *eventbus.Bus
	Endpoints Endpoints
	BaseTools []tools.Tool // used when Tools is nil
	Tools     ToolSource
	Sandbox   SandboxService // nil: no sandboxes
	Prompts   PromptSource   // nil: built-in prompts
	Remote    RemoteService  // nil: no remote computers
	Plugins   PluginService  // nil: no plugins
	Vault     VaultService   // nil: no wallets
	// Modules are the features registered in cmd/server/modules.go.
	Modules    *module.Registry
	Layers     PromptLayers  // nil: only the admin's defaults
	MaxTurns   int           // per agent task
	RunTimeout time.Duration // wall-clock limit per run
	// Limits returns the limits currently saved in the web UI. It is called
	// when a run starts, so a saved change applies to the next run without a
	// restart; nil keeps MaxTurns / RunTimeout.
	Limits func() (maxTurns, leaderMaxTurns int, timeout time.Duration)
	// TurnsUnlimited reports whether runs go without a turn limit (the web
	// setting); nil: always limited.
	TurnsUnlimited func() bool
	// RestartPolicy: what a start does with interrupted runs (auto | ask |
	// off) and how long after the interruption auto still applies. Nil: auto
	// within an hour.
	RestartPolicy func() (mode string, within time.Duration)
	Sessions      SessionFactory
	Log           *slog.Logger
}

func New(o Options) *Runner {
	ctx, stop := context.WithCancelCause(context.Background())
	r := &Runner{
		store: o.Store, bus: o.Bus, endpoints: o.Endpoints, baseTools: o.BaseTools, toolSource: o.Tools, sandbox: o.Sandbox, prompts: o.Prompts, remote: o.Remote, plugins: o.Plugins, vault: o.Vault, mods: o.Modules, traits: newTraitTable(o.Modules), layers: o.Layers,
		maxTurns: o.MaxTurns, runTimeout: o.RunTimeout, limits: o.Limits, turnsUnlimited: o.TurnsUnlimited, restartPolicy: o.RestartPolicy, newSess: o.Sessions, log: o.Log,
		baseCtx: ctx, stop: stop, cancels: map[string]context.CancelCauseFunc{}, pauses: map[string]string{}, solos: map[string]*soloInbox{},
	}
	if r.newSess == nil {
		r.newSess = provider.New
	}
	if fs, ok := o.Sandbox.(RunFileStore); ok && o.Sandbox != nil {
		r.files = fs
	}
	if r.log == nil {
		r.log = slog.Default()
	}
	if r.maxTurns <= 0 {
		r.maxTurns = 20
	}
	if r.runTimeout <= 0 {
		r.runTimeout = 30 * time.Minute
	}
	return r
}

// NoTurnLimit is the turn count a run gets when the turn limits are switched
// off: large enough never to be reached, so the agent loop stays as it is and
// only the run's time limit ends the work. unlimitedTurns tells it apart, so
// nobody is told "you have 1073741824 turns".
const NoTurnLimit = 1 << 30

func unlimitedTurns(n int) bool { return n >= NoTurnLimit }

// runLimits returns the turn and time limits for a run that starts now:
// savedLimits, with both turn limits lifted when the web setting says so.
func (r *Runner) runLimits() (maxTurns, leaderMaxTurns int, timeout time.Duration) {
	maxTurns, leaderMaxTurns, timeout = r.savedLimits()
	if r.turnsUnlimited != nil && r.turnsUnlimited() {
		maxTurns, leaderMaxTurns = NoTurnLimit, NoTurnLimit
	}
	return maxTurns, leaderMaxTurns, timeout
}

// savedLimits returns the turn and time limits as saved in the web UI, or the
// environment defaults while none were saved (or when the runner has no live
// source). A conversation reply uses these even when runs are unlimited: it
// has no time limit to stop it.
func (r *Runner) savedLimits() (maxTurns, leaderMaxTurns int, timeout time.Duration) {
	maxTurns, timeout = r.maxTurns, r.runTimeout
	if r.limits != nil {
		mt, lt, to := r.limits()
		if mt > 0 {
			maxTurns = mt
		}
		if lt > 0 {
			leaderMaxTurns = lt
		}
		if to > 0 {
			timeout = to
		}
	}
	if maxTurns <= 0 {
		maxTurns = 20
	}
	if leaderMaxTurns <= 0 {
		// No leader limit configured: keep the historical three-times headroom
		// for the leader and the commander.
		leaderMaxTurns = maxTurns * 3
	}
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	return maxTurns, leaderMaxTurns, timeout
}

// research returns the research tools for a new run or conversation.
func (r *Runner) research() (toolcfg.Kit, error) {
	if r.toolSource == nil {
		return toolcfg.Kit{Tools: r.baseTools}, nil
	}
	return r.toolSource.Research()
}

// StartRequest starts either a solo run (Endpoint+Model) or a team run (Team).
type StartRequest struct {
	Prompt   string
	Endpoint string
	Model    string
	Team     *core.Team
	UserID   string
	// ContestID groups runs started together on the same question.
	ContestID string
	// Mission the run belongs to; nil starts a mission of its own.
	Mission *core.Mission
	// Label is a short title for a mission of its own ("" = written later).
	Label string
	// Stage is the run's part in a review mission; Reads lists runs of the
	// mission whose boards it may read.
	Stage string
	Reads []string
	// Files are attachments from the conversation, copied into the team
	// NAS (or the researcher's workspace).
	Files []StartFile
	// ProjectID of a mission of its own (a team's own project wins).
	ProjectID string
	// Acceptance / BudgetMinutes of a mission of its own (00038): what done
	// means and how much time it is worth. Without criteria the team sets its
	// own before assigning work.
	Acceptance    []string
	BudgetMinutes int
	// NoteFields: the fields whiteboard notes of a mission of its own may
	// fill in (00042).
	NoteFields []string
	// ContinueFrom is an earlier run whose team NAS is copied into this one.
	ContinueFrom string
	// PrivateBriefs: material for one member only, by member name; it goes
	// into that member's instructions and nobody else's (private.go).
	PrivateBriefs map[string]string
}

var ErrBadRequest = errors.New("bad request")

func badRequest(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadRequest, fmt.Sprintf(format, a...))
}

// noteSeats records each seat's role; kbPrincipal reads it back for p_role.
func (rs *runState) noteSeats(seats ...seat) {
	if rs == nil || len(seats) == 0 {
		return
	}
	if rs.agentRoles == nil {
		rs.agentRoles = make(map[string]string, len(seats))
	}
	for _, s := range seats {
		rs.agentRoles[s.info.ID] = string(s.info.Role)
	}
}

// seat is a resolved agent: config plus its endpoint and model settings.
type seat struct {
	info  core.TeamAgent
	ep    config.Endpoint
	model config.Model
}

func (r *Runner) resolve(a core.AgentConfig, id string, role core.AgentRole) (seat, error) {
	ep, ok := r.endpoints.Get(a.Endpoint)
	name := strings.TrimSpace(a.Name)
	if name == "" {
		name = id
	}
	switch {
	case !ok:
		return seat{}, badRequest("%s: model endpoint %q not found", name, a.Endpoint)
	case !ep.Available():
		return seat{}, badRequest("%s: model endpoint \"%s\" has no API key yet", name, ep.Name)
	case strings.TrimSpace(a.Model) == "":
		return seat{}, badRequest("%s: no model chosen", name)
	}
	return seat{
		info:  core.TeamAgent{ID: id, Name: name, Role: role, Endpoint: ep.ID, Model: strings.TrimSpace(a.Model), Duty: strings.TrimSpace(a.Duty)},
		ep:    ep,
		model: ep.Model(strings.TrimSpace(a.Model)),
	}, nil
}

// Start validates the request, creates the run and launches it.
func (r *Runner) Start(ctx context.Context, req StartRequest) (core.Run, error) {
	req.Prompt = strings.TrimSpace(req.Prompt)
	if req.Prompt == "" {
		return core.Run{}, badRequest("The task is empty")
	}

	var seats []seat
	nr := store.NewRun{Prompt: req.Prompt, CreatedBy: req.UserID, ContestID: req.ContestID}
	if req.Team == nil {
		s, err := r.resolve(core.AgentConfig{Name: "单智能体", Endpoint: req.Endpoint, Model: req.Model}, "researcher", core.RoleSolo)
		if err != nil {
			return core.Run{}, err
		}
		seats = []seat{s}
		nr.Kind, nr.Endpoint, nr.Model = core.RunSolo, s.ep.ID, s.model.ID
	} else {
		cfg := req.Team.Config
		if err := ValidateTeam(cfg); err != nil {
			return core.Run{}, fmt.Errorf("%w: %s", ErrBadRequest, err.Error())
		}
		leader, err := r.resolve(cfg.Leader, "leader", core.RoleLeader)
		if err != nil {
			return core.Run{}, err
		}
		seats = append(seats, leader)
		for i, m := range cfg.Members {
			s, err := r.resolve(m, fmt.Sprintf("member-%d", i+1), core.RoleMember)
			if err != nil {
				return core.Run{}, err
			}
			seats = append(seats, s)
		}
		nr.Kind, nr.Endpoint, nr.Model = core.RunTeam, leader.ep.ID, leader.model.ID
		nr.TeamID, nr.TeamName, nr.Team = req.Team.ID, req.Team.Name, &cfg
	}

	kit, err := r.research()
	if err != nil {
		return core.Run{}, badRequest("%s", err.Error())
	}
	sandboxOn := r.sandboxReady(ctx, kit.Snapshot)
	var remotes []core.RemoteComputer
	if r.remote != nil && req.Team != nil && req.Team.ID != "" {
		remotes = withoutNative(r.remote.ForTeam(req.Team.ID), kit.Snapshot, sandboxOn)
		if kit.Snapshot != nil {
			kit.Snapshot.Remote = remoteRefs(remotes)
		}
	}
	var plugins []core.Plugin
	if r.plugins != nil && req.Team != nil && req.Team.ID != "" {
		plugins = r.plugins.ForTeam(req.Team.ID)
	}
	nr.Tools = kit.Snapshot
	if req.ContinueFrom != "" && !sandboxOn {
		req.Prompt += "\n\n（注意：这次没有电脑和共享文件夹可用，上一次的文件没能带过来。）"
		nr.Prompt = req.Prompt
	}
	if len(req.Files) > 0 {
		dir := "/nas/attachments"
		if req.Team == nil {
			dir = "/workspace/attachments"
		}
		req.Prompt += filesNote(req.Files, dir, sandboxOn)
		nr.Prompt = req.Prompt
	}

	mission := req.Mission
	project := req.ProjectID
	if req.Team != nil && req.Team.ProjectID != "" {
		project = req.Team.ProjectID
	}
	if mission != nil && req.Team != nil && req.Team.ProjectID != "" && mission.ProjectID != "" && req.Team.ProjectID != mission.ProjectID {
		return core.Run{}, badRequest("Team \"%s\" belongs to another project", req.Team.Name)
	}
	if mission == nil {
		acceptance, err := cleanAcceptance(req.Acceptance)
		if err != nil {
			return core.Run{}, badRequest("%s", err.Error())
		}
		_, _, limit := r.runLimits()
		budget, err := cleanBudget(req.BudgetMinutes, limit)
		if err != nil {
			return core.Run{}, badRequest("%s", err.Error())
		}
		by := ""
		if len(acceptance) > 0 {
			by = "user"
		}
		fields, err := cleanNoteFields(req.NoteFields)
		if err != nil {
			return core.Run{}, badRequest("%s", err.Error())
		}
		m, err := r.store.CreateMission(ctx, store.NewMission{
			Title: req.Prompt, Label: cleanTitle(req.Label), Kind: string(nr.Kind), CreatedBy: req.UserID, UseKB: true, Dispatched: true,
			ProjectID: project, Acceptance: acceptance, AcceptanceBy: by, BudgetMinutes: budget, NoteFields: fields,
		})
		if err != nil {
			return core.Run{}, err
		}
		mission = &m
	}
	nr.MissionID, nr.Label, nr.Stage, nr.ProjectID = mission.ID, mission.Label, req.Stage, mission.ProjectID

	run, err := r.store.CreateRun(ctx, nr)
	if err != nil {
		return core.Run{}, err
	}
	agents := make([]core.TeamAgent, 0, len(seats))
	for _, s := range seats {
		agents = append(agents, s.info)
	}
	rs := &runState{id: run.ID, r: r, research: kit.Tools, kit: kit, sandboxOn: sandboxOn, remote: remotes, plugins: plugins, mission: *mission,
		teamName: nr.TeamName, stage: req.Stage, hub: r.hubFor(*mission), project: mission.ProjectID}
	rs.createdBy = req.UserID
	rs.privateBriefs = req.PrivateBriefs
	rs.noteSeats(seats...)
	if req.Team != nil {
		rs.teamID = req.Team.ID
		if r.vault != nil && rs.teamID != "" {
			ws, err := r.vault.List(ctx, rs.project, rs.teamID)
			rs.hasWallet = err == nil && len(ws) > 0
		}
	}
	rs.skills = r.loadSkills(ctx, rs.project)
	r.loadModules(ctx, rs)
	if rs.hub != nil {
		rs.hub.track(run.ID)
		if len(req.Reads) > 0 {
			rs.hub.allow(run.ID, req.Reads...)
		}
	}
	rs.emit("", 0, core.EvRunCreated, core.RunCreatedPayload{
		Kind: nr.Kind, Endpoint: nr.Endpoint, Model: nr.Model, Prompt: req.Prompt, TeamName: nr.TeamName, Agents: agents,
	})
	if req.ContinueFrom != "" && sandboxOn {
		if n, err := r.sandbox.CopyNAS(ctx, req.ContinueFrom, run.ID); err != nil {
			r.log.Warn("carry over the earlier NAS", "run", run.ID, "from", req.ContinueFrom, "err", err)
			rs.emit("", 0, core.EvAgentError, core.AgentErrorPayload{Message: "上一次的共享文件夹没能复制过来：" + err.Error()})
		} else {
			r.log.Info("carried over the earlier NAS", "run", run.ID, "from", req.ContinueFrom, "files", n)
		}
	}
	r.placeFiles(ctx, rs, req.Team != nil, req.Files)

	r.launch(run.ID, func(runCtx context.Context) core.RunFinishedPayload {
		if req.Team == nil {
			return r.runSolo(runCtx, rs, seats[0], req.Prompt)
		}
		return r.runTeam(runCtx, rs, seats[0], seats[1:], req.Prompt)
	}, rs)
	return run, nil
}

// launch runs a run in the background under its time limit, cancellable
// through Cancel, and records how it ended.
func (r *Runner) launch(runID string, run func(context.Context) core.RunFinishedPayload, rs *runState) {
	// Read once per run: a limit saved while an earlier run is going applies
	// to this one, without a restart.
	rs.maxTurns, rs.leaderMaxTurns, rs.timeout = r.runLimits()
	rs.launched = time.Now()
	timeoutCtx, cancelTimeout := context.WithTimeout(r.baseCtx, rs.timeout)
	runCtx, cancel := context.WithCancelCause(timeoutCtx)
	r.mu.Lock()
	r.cancels[runID] = cancel
	r.mu.Unlock()
	r.wg.Add(1)
	stopBudget := r.startBudgetTimer(runID, rs)
	stopDeadline := r.startDeadlineTimer(runID, rs)
	go func() {
		defer r.wg.Done()
		defer stopBudget()
		defer stopDeadline()
		defer func() {
			r.mu.Lock()
			delete(r.cancels, runID)
			delete(r.pauses, runID)
			r.mu.Unlock()
			cancel(nil)
			cancelTimeout()
		}()
		r.finish(runCtx, rs, run(runCtx))
	}()
}

// finish records the final state: run row first, so clients reacting to
// run.finished read the final state.
func (r *Runner) finish(ctx context.Context, rs *runState, result core.RunFinishedPayload) {
	if ctx.Err() != nil && (result.Status == core.RunFailed || result.Status == "") && errors.Is(context.Cause(ctx), errServerShutdown) {
		r.interrupted(rs)
		return
	}
	if ctx.Err() != nil && (result.Status == core.RunFailed || result.Status == "") {
		switch cause := context.Cause(ctx); {
		case errors.Is(cause, errPausedByUser):
			reason := r.takePauseReason(rs.id)
			if reason == "" {
				reason = "operator paused the run"
			}
			result.Status, result.Error = core.RunPaused, "paused: "+reason
		case errors.Is(cause, errCancelledByUser):
			result.Status, result.Error = core.RunCancelled, errCancelledByUser.Error()
		case errors.Is(cause, context.DeadlineExceeded):
			result.Status, result.Error = core.RunExhausted, fmt.Sprintf("reached the %s time limit", rs.timeout)
		default:
			result.Status, result.Error = core.RunCancelled, "stopped because the server shut down"
		}
	}
	if result.Status == "" {
		result.Status = core.RunFailed
	}
	result.Usage, result.CostUSD, result.Turns = rs.totals()
	persistCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := r.store.FinishRun(persistCtx, rs.id, result); err != nil {
		r.log.Error("finish run", "run", rs.id, "err", err)
	}
	// How far it got. A run that was cut off (out of turns, out of time,
	// cancelled, broken, paused) records what it had done, what it was doing
	// and what to do next, so whoever carries it on — a person, or the agent
	// the resume starts — does not have to work it out from file times.
	r.saveProgress(rs, result)
	if result.Status == core.RunPaused {
		// The reason has its own column, so the UI can show it and the next
		// resume can clear it.
		reason := strings.TrimPrefix(result.Error, "paused: ")
		if ps, ok := r.store.(pauseReasonStore); ok {
			if err := ps.SetRunPauseReason(persistCtx, rs.id, reason); err != nil {
				r.log.Error("record pause reason", "run", rs.id, "err", err)
			}
		} else {
			r.log.Warn("store cannot record a pause reason", "run", rs.id)
		}
		r.log.Info("run paused; it can be resumed", "run", rs.id, "reason", reason)
	}
	rs.emit("", 0, core.EvRunFinished, result)
	if result.Status != core.RunPaused && r.baseCtx.Err() == nil {
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			r.reapRun(rs)
		}()
	}
	// A paused run has not finished: no dossier, no audit and no mission
	// completion yet; they happen when it really ends.
	if result.Status != core.RunPaused && rs.teamName != "" {
		r.recordDossierSoon(rs.id)
	}
	if result.Status != core.RunPaused && rs.teamName != "" && r.baseCtx.Err() == nil {
		// A project that audits risky runs looks at this one now.
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			r.maybeAudit(rs.id)
		}()
	}
	if rs.hub != nil {
		rs.hub.leave(rs.id, result)
	}
	if rs.sandboxOn {
		if err := r.sandbox.Release(persistCtx, rs.id); err != nil {
			r.log.Warn("release sandboxes", "run", rs.id, "err", err)
		}
	}
	if result.Status == core.RunPaused {
		return
	}
	if done, err := r.store.FinishMissionIfDone(persistCtx, rs.mission.ID); err != nil {
		r.log.Error("finish mission", "mission", rs.mission.ID, "err", err)
	} else if done {
		r.log.Info("mission finished; its whiteboards are now in the knowledge base", "mission", rs.mission.ID)
		r.dropHub(rs.mission.ID)
		// Roll the mission's output up to project scope. Best effort: the hook
		// only logs a failure, it never fails the finish path (the mission is
		// already finished by the statement above).
		r.writeMissionEndSummary(persistCtx, rs.mission.ID)
		if r.missionDone != nil {
			r.missionDone(rs.mission.ID)
		}
	}
}

// interrupted records a run the shutdown cut off without ending it: its
// spending so far and an event saying why it stopped, but no final status.
// The row stays "running", so the next start marks it interrupted, builds its
// progress snapshot and recovers it on the same path as a run a crash cut off.
// No dossier, audit or mission end: the run has not ended.
func (r *Runner) interrupted(rs *runState) {
	persistCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u, cost, turns := rs.totals()
	if st, ok := r.store.(usageStore); ok {
		if err := st.SetRunUsage(persistCtx, rs.id, u, cost); err != nil {
			r.log.Warn("record usage of an interrupted run", "run", rs.id, "err", err)
		}
	}
	rs.emit("", 0, core.EvRunInterrupted, core.RunInterruptedPayload{Reason: "服务关闭（部署或重启），任务没有结束，下次启动时恢复", Turns: turns})
	if rs.sandboxOn {
		if err := r.sandbox.Release(persistCtx, rs.id); err != nil {
			r.log.Warn("release sandboxes", "run", rs.id, "err", err)
		}
	}
	r.log.Info("run interrupted by the shutdown; the next start recovers it", "run", rs.id)
}

// Cancel stops a running run; it reports whether the run was active.
func (r *Runner) Cancel(runID string) bool {
	r.mu.Lock()
	cancel, ok := r.cancels[runID]
	r.mu.Unlock()
	if ok {
		cancel(errCancelledByUser)
	}
	return ok
}

// Pause stops a running run and keeps it resumable; the reason is recorded
// when the run reaches finish. It reports whether the run was active.
func (r *Runner) Pause(runID, reason string) bool {
	r.mu.Lock()
	cancel, ok := r.cancels[runID]
	if ok {
		r.pauses[runID] = reason
	}
	r.mu.Unlock()
	if ok {
		cancel(errPausedByUser)
	}
	return ok
}

// takePauseReason returns why a run was paused and forgets it.
func (r *Runner) takePauseReason(runID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	reason := r.pauses[runID]
	delete(r.pauses, runID)
	return reason
}

// Shutdown stops all runs and waits for them to leave a resumable record: a
// run cut off by the shutdown stays "running" for the next start to recover.
func (r *Runner) Shutdown(timeout time.Duration) {
	r.stop(errServerShutdown)
	done := make(chan struct{})
	go func() { r.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
		r.log.Warn("runner shutdown timed out")
	}
}

// soloInboxSize is how many steer messages a solo run's inbox holds; a
// message that arrives when it is full is refused instead of blocking the
// run or the caller.
const soloInboxSize = 8

// soloInbox is a solo run's channel from the Commander: a message waits
// here until the agent takes it at the start of its next round. Unlike a
// team, a solo run has no leader to wake with wait_for_messages.
type soloInbox struct {
	ch chan string
	rs *runState // for recording the message event
	to string    // the solo agent's lane
}

// registerSoloInbox makes the run's inbox visible to SteerRun.
func (r *Runner) registerSoloInbox(runID string, rs *runState, to string) *soloInbox {
	in := &soloInbox{ch: make(chan string, soloInboxSize), rs: rs, to: to}
	r.mu.Lock()
	if r.solos == nil {
		r.solos = map[string]*soloInbox{}
	}
	r.solos[runID] = in
	r.mu.Unlock()
	return in
}

// dropSoloInbox is called when the run ends: a steer after that is
// refused as "ended" instead of piling up in a channel nobody reads.
func (r *Runner) dropSoloInbox(runID string) {
	r.mu.Lock()
	delete(r.solos, runID)
	r.mu.Unlock()
}

func (r *Runner) soloInboxFor(runID string) *soloInbox {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.solos[runID]
}

// take drains the inbox without blocking: the runner and the agent must
// never wait for the model or for a person.
func (in *soloInbox) take() string {
	var b strings.Builder
	for {
		select {
		case msg := <-in.ch:
			b.WriteString("\n" + msg)
		default:
			return b.String()
		}
	}
}

func (r *Runner) runSolo(ctx context.Context, rs *runState, s seat, prompt string) core.RunFinishedPayload {
	return r.runSoloWith(ctx, rs, s, prompt, nil)
}

// runSoloWith runs a single agent; with resume it restores what the agent
// already knew and tells it to carry on instead of starting over.
func (r *Runner) runSoloWith(ctx context.Context, rs *runState, s seat, prompt string, resume *soloResume) core.RunFinishedPayload {
	ms := moduleSeat(rs, prompts.Researcher, s.info.ID)
	notes := r.arrangeLines(ms, map[string]string{
		"notes": toolNotes(prompts.Researcher, rs.mission.UseKB, rs.sandboxOn, nil), "vision": visionLine(rs.sandboxOn, s.model.Vision, prompts.Researcher), "skills": skillLine(rs.skills),
	})
	sys := r.system(ctx, rs, prompts.Researcher, s, map[string]string{"tools": notes})
	a, err := r.newAgent(rs, s, sys, tools.NewRegistry(r.arrangeTools(ctx, ms, map[string][]tools.Tool{
		"research": rs.research, "own": r.ownTools(rs, s.info.ID), "sandbox": r.sandboxTools(rs, s.info.ID, sandbox.AccessSolo), "image": r.imageTools(rs, s, sandbox.AccessSolo),
	})...))
	if err != nil {
		return core.RunFinishedPayload{Status: core.RunFailed, Error: err.Error()}
	}
	// Steering: a solo run has no leader to wait for messages, so the
	// Commander's messages wait in this run's inbox; the agent takes them
	// at the start of each round and sees them as the user's next message.
	in := r.registerSoloInbox(rs.id, rs, a.id())
	defer r.dropSoloInbox(rs.id)
	a.mail = in.take
	a.mailAtRoundStart = true
	// Its context is kept after every round, so the run can be resumed (after
	// a restart, a stop or running out of turns) with its tool results intact.
	r.keepHistory(rs, a)
	input := prompt + soloGoal(rs.mission, rs)
	if resume != nil {
		remembers := resume.restore(r, a)
		if !remembers {
			// Runs from before contexts were kept have none saved; their event
			// log still holds every turn and tool result, so replay it.
			if n, err := r.replayHistory(ctx, a, rs.id); err != nil {
				r.log.Warn("rebuild context from the event log", "run", rs.id, "err", err)
			} else if n > 0 {
				remembers = true
				r.log.Info("rebuilt context from the event log", "run", rs.id, "turns", n)
			}
		}
		input = resume.input(prompt, remembers)
	}
	// Like a leader, a single agent running low on turns is told so while
	// there is still time to write its answer.
	a.wrapUp = "【提醒：你只剩 %d 轮了。不要再开始新的检索或实验，用已有的结果写出最终答案（直接回复，不调用工具）；没核实、没做完的如实写明。】"
	a.wrapUpAt = 4
	a.clock = r.runClock(rs)
	a.setStatus(core.AgentWorking)
	out, err := a.runTask(ctx, input)
	if err == nil && out.exhausted && ctx.Err() == nil {
		// Out of turns with nothing written: one last turn to write what it
		// has, so the run's work does not end as an empty answer. Still
		// recorded as not finished.
		last, lerr := a.runTaskN(ctx, "回合数已经用完。这是最后一次：不要再调用任何工具，根据目前掌握的信息直接写出最终答案；没核实、没做完的如实写明。", nil, 1)
		if lerr == nil && strings.TrimSpace(last.text) != "" {
			out.text = last.text
		}
	}
	a.setStatus(core.AgentDone)
	switch {
	case err != nil:
		return core.RunFinishedPayload{Status: core.RunFailed, Error: err.Error()}
	case out.stop == core.StopRefusal:
		return core.RunFinishedPayload{Status: core.RunRefused, Error: out.detail}
	case out.exhausted:
		return core.RunFinishedPayload{Status: core.RunExhausted, Error: fmt.Sprintf("stopped after %d turns", rs.maxTurns), FinalText: strings.TrimSpace(out.text)}
	}
	res := core.RunFinishedPayload{Status: core.RunSucceeded, FinalText: out.text}
	if out.stop == core.StopMaxTokens {
		res.Error = "output truncated at max_tokens"
	}
	return res
}

// ---- per-run state shared by its agents ----

type runState struct {
	modState
	// privateBriefs: material for one member only, by member name (private.go).
	privateBriefs map[string]string
	id            string
	r             *Runner
	conv          bool // id is a conversation, not a run
	// research tools of this run; built once so agents share the call budget
	research  []tools.Tool
	mission   core.Mission // zero for conversations
	kit       toolcfg.Kit
	sandboxOn bool                  // agents get sandboxes (settings allow it and the service is up)
	remote    []core.RemoteComputer // remote computers the team may use in this run
	plugins   []core.Plugin         // plugins the team may use in this run
	skills    []store.ProjectSkill  // the project's enabled skills when the run started (skill_agent.go)
	memos     memos                 // private memos per agent
	// reads: the files each agent read in this run, with the sha256 of
	// their content then (read-before-write, see readbeforewrite.go).
	reads    readStates
	teamName string
	teamID   string // "" for single agents and conversations
	project  string
	// createdBy is the human who started the run (runs.created_by). Only this
	// person is known by user id; the seats are agent ids, not users.
	createdBy string
	// agentRoles: seat id -> seat role, read back as kb_can_read's p_role.
	agentRoles map[string]string
	hasWallet  bool // the team had a wallet when the run started
	hub        *hub // multi-team missions
	stage      string
	// maxTurns / leaderMaxTurns / timeout: the limits taken when this run
	// started; leaderMaxTurns applies to the leader and the commander.
	maxTurns       int
	leaderMaxTurns int
	timeout        time.Duration
	// launched: when this launch began; the time limit counts from it.
	launched time.Time
	// nasSync: one pull of remote team directories at a time (and the
	// seeding: seeded[computer] once the NAS was brought there).
	nasSync sync.Mutex
	seeded  map[string]bool
	// seededFiles[computer]: the NAS files (nas/…) the seed brought there.
	seededFiles map[string]map[string]bool
	// pastTurns: per agent, the last turn number of a resumed run so far.
	pastTurns map[string]int
	// offered[computer]: the NAS files (nas/…) already sent there or come
	// from there; the next seed brings only the others.
	offered map[string]map[string]bool

	// emitMu makes "persist + publish" atomic so live subscribers receive a
	// run's events in ID order. Clients and the WebSocket de-duplicate by
	// "ID <= last seen", so out-of-order delivery would drop events.
	emitMu sync.Mutex

	mu    sync.Mutex
	usage core.Usage
	cost  float64
	turns int
	// flushing: a write of the running totals is scheduled.
	flushing bool
	flushMu  sync.Mutex // one write at a time, so they land in order
}

// usageFlushEvery: how often a run's running totals reach the run row, so
// the run list shows tokens and cost while the run is going.
var usageFlushEvery = 2 * time.Second

// usageStore records a run's running totals.
type usageStore interface {
	SetRunUsage(ctx context.Context, id string, u core.Usage, cost float64) error
}

func (rs *runState) add(u core.Usage, cost float64) {
	rs.mu.Lock()
	rs.usage.Add(u)
	rs.cost += cost
	rs.turns++
	schedule := !rs.conv && rs.r != nil && rs.id != "" && !rs.flushing
	if schedule {
		rs.flushing = true
	}
	rs.mu.Unlock()
	if schedule {
		time.AfterFunc(usageFlushEvery, rs.flushUsage)
	}
}

// flushUsage writes the running totals to the run row. The store ignores
// it once the run has finished, so the final totals always win.
func (rs *runState) flushUsage() {
	st, ok := rs.r.store.(usageStore)
	if !ok {
		rs.mu.Lock()
		rs.flushing = false
		rs.mu.Unlock()
		return
	}
	rs.flushMu.Lock()
	defer rs.flushMu.Unlock()
	rs.mu.Lock()
	rs.flushing = false
	u, cost := rs.usage, rs.cost
	rs.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := st.SetRunUsage(ctx, rs.id, u, cost); err != nil {
		rs.r.log.Warn("record running usage", "run", rs.id, "err", err)
	}
}

func (rs *runState) totals() (core.Usage, float64, int) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.usage, rs.cost, rs.turns
}

// emit persists an event and publishes it; it returns the event ID (0 if
// persisting failed, in which case the event is still published live).
func (rs *runState) emit(agent string, parent int64, typ core.EventType, payload any) int64 {
	raw, err := json.Marshal(payload)
	if err != nil {
		rs.r.log.Error("marshal event", "type", typ, "err", err)
		return 0
	}
	ev := rs.event(agent, typ, raw)
	ev.ParentID = parent
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rs.emitMu.Lock()
	defer rs.emitMu.Unlock()
	if err := rs.r.store.AppendEvent(ctx, &ev); err != nil {
		rs.r.log.Error("append event", "type", typ, "run", rs.id, "err", err)
	}
	rs.r.bus.Publish(ev)
	return ev.ID
}

func (rs *runState) ephemeral(agent string, typ core.EventType, payload any) {
	raw, _ := json.Marshal(payload)
	rs.r.bus.Publish(rs.event(agent, typ, raw))
}

func (rs *runState) event(agent string, typ core.EventType, raw json.RawMessage) core.Event {
	ev := core.Event{AgentID: agent, Type: typ, Payload: raw, TS: time.Now()}
	if rs.conv {
		ev.ConversationID = rs.id
	} else {
		ev.RunID = rs.id
	}
	return ev
}
