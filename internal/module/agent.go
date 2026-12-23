package module

import (
	"context"
	"errors"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/tools"
)

// Role is the kind of agent a contribution is for: prompts.Researcher (a
// solo run), Member, Leader, Commander or Auditor.
type Role = prompts.Role

// Run is what a module sees of the run, or the Commander's conversation, an
// agent works in.
type Run interface {
	// ID is "" in LoadRun when a run starts: the run is recorded after the
	// modules have loaded, with what they added to Tools.
	ID() string
	ProjectID() string
	// TeamID is "" for solo runs and the Commander.
	TeamID() string
	// Value and SetValue keep what a module loaded for this run (RunLoader),
	// under a key of the module's own unexported type.
	Value(key any) any
	SetValue(key, v any)
	// Participant finds the team behind a handle (e.g. K7) in this run's
	// multi-team mission; ErrNoMission when the run is in none.
	Participant(ctx context.Context, handle string) (Participant, error)

	// Tools is the run's record of its tools (settings, what the team was
	// given). Additions in LoadRun when the run starts are kept with the
	// run. For the Commander, the settings its reply works with.
	Tools() *core.ToolSnapshot
	// Sandbox: the run's agents have computers (sandboxes) and the team a
	// shared directory on the platform (NAS).
	Sandbox() bool
	// NAS is the team's shared directory; nil when the run has none.
	NAS() NAS
	// Downloader and Budget are the run's web downloads and their call
	// budget; nil Downloader: no web access.
	Downloader() *tools.Downloader
	Budget() *tools.Budget
	// KnowledgeBase: the run's mission lets its agents search the
	// knowledge base. false for the Commander, who always may.
	KnowledgeBase() bool
	// Peers are the other runs of this run's multi-team mission whose work it
	// may see while they go on (the boards mission_boards shows): the teams
	// of a mission done together, the reviewed teams of a review. together is
	// false when the run has no such mission; teams in a contest see nothing
	// of each other.
	Peers() (peers []Peer, together bool)
	// AskPerson asks a person on the run page whether an agent's action
	// may go ahead, and waits for the answer (at most 30 minutes, or until
	// the run ends). nil: approved; otherwise an error that tells the
	// model why not. Only a.Name, Title, Detail and Reason are used.
	AskPerson(ctx context.Context, agent string, a Action) error
}

// Participant is a team taking part in a multi-team mission.
type Participant struct {
	ProjectID, TeamID string
}

// Peer is another run of the same mission: Name is how its team is called
// there (板2), which does not say who it is.
type Peer struct{ Run, Name string }

// ErrNoMission: the run is not part of a multi-team mission.
var ErrNoMission = errors.New("not in a multi-team mission")

// Seat is the agent a contribution is for.
type Seat struct {
	Role    Role
	AgentID string
	Run     Run
	// Gate is the Commander's approvals; nil for every other role.
	Gate Gate
	// Files keeps account of the files the agent reads and writes.
	Files Files
	// Vision: the agent's model sees pictures.
	Vision bool
}

// ToolProvider gives an agent tools. The platform places them by the
// module's ID in its layout for the role, so agents keep getting their
// tools in the same order.
type ToolProvider interface {
	Module
	Tools(ctx context.Context, s Seat) []tools.Tool
}

// PromptProvider adds to the {{tools}} part of an agent's system prompt,
// placed like its tools. "" adds nothing.
type PromptProvider interface {
	Module
	PromptLine(s Seat) string
}

// RunLoader is called when a run starts and when it is resumed, before any
// agent is made: what a module needs to know for the whole run is loaded
// here, once, and kept with Run.SetValue.
type RunLoader interface {
	Module
	LoadRun(ctx context.Context, r Run)
}

// ToolTrait is what the platform knows about a tool besides its spec.
type ToolTrait struct {
	Name string
	// Group and Catalog are its line on the admin tools page; a tool with no
	// Catalog line is not listed.
	Group, Catalog string
	// ReadOnly: a resumed run may simply repeat the call.
	ReadOnly bool
	// Risky: it has consequences outside the platform that cannot be taken
	// back, so a run unsure whether it went through holds for a person.
	Risky bool
	// Progress is how the progress snapshot words a call; "" words it
	// "调用了 <name>".
	Progress string
	// Audit is the risk reason an audit gives for a run that used it.
	Audit string
	// Kind is the work it does on a computer, which the platform's accounts
	// of a run (progress, receipts, audits, dossiers) count and describe.
	Kind ToolKind
}

// ToolKind is the work a tool does on a computer.
type ToolKind string

const (
	// KindCommand runs a shell command (input "command"); its result is
	// JSON with exit_code, stdout and stderr.
	KindCommand ToolKind = "command"
	// KindRead, KindWrite and KindList read, write and list files (input
	// "path").
	KindRead  ToolKind = "read"
	KindWrite ToolKind = "write"
	KindList  ToolKind = "list"
	// KindDownload saves a URL (input "url") at a path (input "path").
	KindDownload ToolKind = "download"
	// KindExternal calls a service outside the platform (a plugin); unless
	// ReadOnly, the call may change something there, and the agent's
	// receipt lists it with its result.
	KindExternal ToolKind = "external"
)

// RunTraitProvider says what is known about tools a module gives a run
// whose names are not known in advance (a plugin's tools).
type RunTraitProvider interface {
	Module
	RunToolTrait(r Run, name string) (ToolTrait, bool)
}

// TeamDescriber adds what a module knows about a team to the Commander's
// list of teams (e.g. "plugins": the plugins it may use); nil: nothing.
type TeamDescriber interface {
	Module
	DescribeTeam(t core.Team) map[string]any
}

// RunFinisher is told when a run has ended for good (not when it pauses or
// the server shuts down), to clean up what it left outside the platform.
type RunFinisher interface {
	Module
	FinishRun(ctx context.Context, r Run)
}

// ReplyEnder is told when a reply of the Commander is over: what its
// commands left running ends, and its computer is given up until the next
// one (its files stay). A conversation has no end of its own.
type ReplyEnder interface {
	Module
	ReplyEnded(ctx context.Context, r Run)
}

// PreviewProvider gives the prompt line a role would get, with sample
// values, for previewing prompts.
type PreviewProvider interface {
	Module
	PreviewLine(role Role) string
}

// TraitProvider says what is known about the tools a module gives.
type TraitProvider interface {
	Module
	ToolTraits() []ToolTrait
}

// Gate is how the Commander's actions are approved: what the user asked
// for runs at once; what the Commander does on its own initiative, and
// anything marked Always, waits for the user in the UI.
type Gate interface {
	// Pass returns once the action may go ahead. A refusal is an error that
	// Declined turns into the tool's answer.
	Pass(ctx context.Context, a Action) (Approval, error)
	// Done records on the approval card how the approved action went;
	// failure is "" when it succeeded.
	Done(a Approval, failure string)
	// Started is Done for an action that started runs: the card links to
	// them.
	Started(a Approval, runIDs ...string)
	// FindTeam resolves a team the user or the Commander named.
	FindTeam(ctx context.Context, ref string) (core.Team, error)
	// User is the person whose message the Commander is answering.
	User() string
}

// Action is something the Commander is about to do.
type Action struct {
	Name, Title, Detail, Reason string
	// Explicit: the user asked for exactly this.
	Explicit bool
	// Always: ask even when the user asked for it.
	Always bool
}

// Approval is a passed gate, handed back to Done.
type Approval struct {
	ID, By, Comment string
}

// NotApproved is a gate refusal, with what the model should be told.
type NotApproved struct{ Msg string }

func (e NotApproved) Error() string { return e.Msg }

// Declined turns a gate refusal into a normal tool result and passes any
// other error on.
func Declined(err error) (string, error) {
	var na NotApproved
	if errors.As(err, &na) {
		return na.Msg, nil
	}
	return "", err
}
