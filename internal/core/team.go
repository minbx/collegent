package core

import "time"

// ---- Team configuration ----

type Topology string

const (
	TopologyHierarchical Topology = "hierarchical"
)

type AgentRole string

const (
	RoleSolo   AgentRole = "solo"
	RoleLeader AgentRole = "leader"
	RoleMember AgentRole = "member"
	// RoleAuditor reviews a finished run; it is in no team.
	RoleAuditor AgentRole = "auditor"
)

// AgentConfig is one seat on a team.
type AgentConfig struct {
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
	// Duty is what this member is responsible for; it goes into their
	// system prompt ({{duty}}, or appended).
	Duty string `json:"duty,omitempty"`
	// DutyKind is the kind of work (a DutyKind) for the model dossier;
	// "" = guessed from the duty. Leaders have none.
	DutyKind string `json:"duty_kind,omitempty"`
}

type TeamConfig struct {
	Topology Topology      `json:"topology"`
	Leader   AgentConfig   `json:"leader"`
	Members  []AgentConfig `json:"members"`
}

type Team struct {
	ID        string     `json:"id"`
	ProjectID string     `json:"project_id"`
	Name      string     `json:"name"`
	Config    TeamConfig `json:"config"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// ---- Team blackboard ----

// Note is an item on a team's whiteboard.
type Note struct {
	ID          string   `json:"id"`
	RunID       string   `json:"run_id"`
	Ref         string   `json:"ref"`    // short per-run reference agents use: n1, n2…
	Author      string   `json:"author"` // agent ID
	Kind        NoteKind `json:"kind"`
	MilestoneID string   `json:"milestone_id,omitempty"`
	Content     string   `json:"content"`
	SourceIDs   []string `json:"source_ids"`
	BasedOn     []string `json:"based_on"` // IDs of the notes this one builds on
	// Commands (c…) this run ran and files on the team NAS (/nas/…) the note
	// rests on, checked when it is posted, like an acceptance criterion's.
	Commands []string `json:"commands"`
	Files    []string `json:"files"`
	// Answers is the question note (ID) this one answers; Supersedes the note
	// it replaces, which is kept and gets SupersededBy.
	Answers      string `json:"answers,omitempty"`
	Supersedes   string `json:"supersedes,omitempty"`
	SupersededBy string `json:"superseded_by,omitempty"`
	// Tags are free labels; Fields the values for the mission's note fields.
	Tags       []string          `json:"tags"`
	Fields     map[string]string `json:"fields,omitempty"`
	Status     NoteStatus        `json:"status"`
	ReviewNote string            `json:"review_note,omitempty"`
	ReviewedBy string            `json:"reviewed_by,omitempty"` // agent ID
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

type MilestoneStatus string

const (
	MilestonePending    MilestoneStatus = "pending"
	MilestoneInProgress MilestoneStatus = "in_progress"
	MilestoneDone       MilestoneStatus = "done"
	MilestoneBlocked    MilestoneStatus = "blocked"
)

// Milestone is a sub-question of the assignment. Claimed means the team
// marked it done; Evidenced means it is done AND backed by at least one note
// about it that the leader reviewed as verified or that cites a fetched
// source. The gap between the two is a signal in itself.
type Milestone struct {
	ID              string          `json:"id"`
	Title           string          `json:"title"`
	Status          MilestoneStatus `json:"status"`
	EvidenceNoteIDs []string        `json:"evidence_note_ids"`
	Comment         string          `json:"comment,omitempty"`
	Claimed         bool            `json:"claimed"`
	Evidenced       bool            `json:"evidenced"`
}

// ---- Final report ----

type Finding struct {
	Text      string   `json:"text"`
	SourceIDs []string `json:"source_ids"`
	// NoteRefs: whiteboard notes (n3…) the finding rests on, for work whose
	// evidence is files, commands and tests rather than web pages.
	NoteRefs []string `json:"note_refs,omitempty"`
	// Commands (c…) and Files (/nas/…) it rests on, as the platform found
	// them: commands this run ran, files on the team NAS.
	Commands []string `json:"commands,omitempty"`
	Files    []string `json:"files,omitempty"`
	// Basis is how the team knows it: observed (seen in a command's output,
	// a file or a source) or inferred (concluded from other things). An
	// inference names the assumption it rests on, so a reader knows what
	// would overturn it.
	Basis      string `json:"basis,omitempty"`
	Assumption string `json:"assumption,omitempty"`
	// Negative marks a "not found / cannot / does not exist" conclusion, and
	// Tried says what was tried before concluding it: one failed attempt is
	// not the same as a thing being absent.
	Negative bool   `json:"negative,omitempty"`
	Tried    string `json:"tried,omitempty"`
	// Problems: what the platform found when it checked the finding — cited
	// evidence that does not exist, an "observed" with nothing behind it, a
	// negative without what was tried. Marked, never a reason to refuse.
	Problems []string `json:"problems,omitempty"`
}

// Mark is the short form of a finding's standing for summaries that go into
// the knowledge base: an inference or a finding that did not check out must
// not be read later as an established fact.
func (f Finding) Mark() string {
	var m string
	if f.Basis == BasisInferred {
		m = "（推断）"
	}
	if len(f.Problems) > 0 {
		m += "（平台核对有问题）"
	}
	return m
}

// How a finding is known.
const (
	BasisObserved = "observed"
	BasisInferred = "inferred"
)

// NextStep is a decision the report leaves to the person or the Commander:
// one option, what it costs, and whether the team recommends it. Only what
// is not the team's to decide.
type NextStep struct {
	Option      string `json:"option"`
	Cost        string `json:"cost,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

type TeamReport struct {
	Summary       string    `json:"summary"`
	Findings      []Finding `json:"findings"`
	Dissent       []string  `json:"dissent"`        // disagreements inside the team and how they were handled
	OpenQuestions []string  `json:"open_questions"` // unresolved / unverified points
	Confidence    string    `json:"confidence"`     // low | medium | high
	// NextSteps: what the reader is asked to decide, with the options.
	NextSteps []NextStep `json:"next_steps,omitempty"`
	// Criteria: the mission's acceptance criteria as the report answered
	// them, with what the platform found when it checked the evidence.
	Criteria []CriterionResult `json:"criteria,omitempty"`
	// Blockers: what members reported they could not go on without, as the
	// platform recorded it (not as the leader summarised it).
	Blockers []Blocker `json:"blockers,omitempty"`
	// UnansweredNotes: question notes on the whiteboard that nobody answered,
	// ruled out or replaced, as the platform found them ("n5：…").
	UnansweredNotes []string `json:"unanswered_notes,omitempty"`
	// Steers: the Commander's mid-run changes of direction (steer_run) and
	// when the leader actually took each one out of its inbox, as the
	// platform recorded it. Sent is not read; read is not complied with.
	Steers []Steer `json:"steers,omitempty"`
}

// Steer is one steer_run guidance and its receipt.
type Steer struct {
	Text   string     `json:"text"`
	SentAt time.Time  `json:"sent_at"`
	ReadAt *time.Time `json:"read_at,omitempty"`
}

// MessageReadPayload records that a message reached its reader: today only a
// Commander's steer, read by the leader at wait_for_messages.
type MessageReadPayload struct {
	From string `json:"from"`
	To   string `json:"to"`
	Text string `json:"text"`
}

type Blocker struct {
	By   string `json:"by"` // member name
	Text string `json:"text"`
}

// Criterion statuses after the platform checked the evidence.
const (
	CriterionMet        = "met"        // claimed met, and the cited evidence holds up
	CriterionClaimed    = "claimed"    // claimed met, but the evidence is missing or contradicts it
	CriterionUnmet      = "unmet"      // the team says it is not met
	CriterionUnanswered = "unanswered" // the report did not answer it
)

type CriterionResult struct {
	Text     string   `json:"text"`
	Status   string   `json:"status"`
	Evidence []string `json:"evidence"` // cited evidence that checked out
	Note     string   `json:"note,omitempty"`
	Problems []string `json:"problems,omitempty"` // what the check found wrong
}

// ---- Team events ----

const (
	EvAgentStatus       EventType = "agent.status"
	EvMessageSent       EventType = "message.sent"
	EvMessageRead       EventType = "message.read" // the leader took a Commander's steer out of its inbox
	EvNoteAdded         EventType = "note.added"
	EvMilestonesPlanned EventType = "milestones.planned"
	EvProgressUpdated   EventType = "progress.updated"
	EvReportSubmitted   EventType = "report.submitted"
	// EvBacklogItem: a work item on the team's backlog was added or changed;
	// the payload is the whole item as it now stands (the latest one wins).
	EvBacklogItem EventType = "backlog.item"
	// EvBreakthrough: a whiteboard note marked as a breakthrough was pushed,
	// checked or refuted; the payload is its whole state (the latest wins).
	EvBreakthrough EventType = "breakthrough.updated"
)

// Breakthrough is a member's finding that changes how teammates can attack
// the same goal: pushed to them at once marked unverified, then confirmed
// or refuted by whoever uses it.
type Breakthrough struct {
	NoteID     string              `json:"note_id"`
	Ref        string              `json:"ref"`
	Author     string              `json:"author"`
	Goal       string              `json:"goal,omitempty"`
	Summary    string              `json:"summary"`
	Status     string              `json:"status"` // unverified, confirmed, refuted
	Recipients []string            `json:"recipients,omitempty"`
	Checks     []BreakthroughCheck `json:"checks,omitempty"`
	At         time.Time           `json:"at"`
}

// BreakthroughCheck is a teammate's verdict after using a breakthrough.
type BreakthroughCheck struct {
	By       string    `json:"by"`
	Result   string    `json:"result"` // confirmed, refuted
	Reason   string    `json:"reason"`
	Evidence []string  `json:"evidence,omitempty"`
	At       time.Time `json:"at"`
}

// BacklogState is where a backlog item stands.
type BacklogState string

const (
	BacklogReady   BacklogState = "ready"   // waiting for the next free member
	BacklogActive  BacklogState = "active"  // a member is on it
	BacklogBlocked BacklogState = "blocked" // stopped: needs the leader's call
	BacklogDone    BacklogState = "done"
	BacklogDropped BacklogState = "dropped" // the leader took it off the list
)

// BacklogAttempt is one member's go at an item: the handover the next one
// gets.
type BacklogAttempt struct {
	Member  string    `json:"member"` // agent ID
	Outcome string    `json:"outcome"`
	Result  string    `json:"result,omitempty"`
	Tried   []string  `json:"tried,omitempty"` // what did not work, so it is not walked again
	Next    string    `json:"next,omitempty"`
	Files   []string  `json:"files,omitempty"`
	Report  string    `json:"report,omitempty"` // where the full report is, when it was long
	At      time.Time `json:"at"`
}

// BacklogItem is one piece of work on a team's backlog. The platform hands
// the next ready item to a member as soon as one is free, so the work does
// not wait for the leader.
type BacklogItem struct {
	ID        string           `json:"id"` // b1, b2…
	Title     string           `json:"title"`
	Task      string           `json:"task"`
	Category  string           `json:"category,omitempty"`
	Goal      string           `json:"goal,omitempty"` // items that attack the same target share it
	Priority  int              `json:"priority"`
	TimeLimit int              `json:"time_limit,omitempty"` // minutes
	Prefer    []string         `json:"prefer,omitempty"`     // agent IDs
	State     BacklogState     `json:"state"`
	Holder    string           `json:"holder,omitempty"` // agent ID while active
	Reason    string           `json:"reason,omitempty"` // why it is blocked or dropped
	Notes     []string         `json:"notes,omitempty"`  // the leader's additions for the next attempt
	Attempts  []BacklogAttempt `json:"attempts,omitempty"`
}

type AgentState string

const (
	AgentWorking AgentState = "working" // calling the model or a tool
	AgentWaiting AgentState = "waiting" // leader waiting for member messages
	AgentIdle    AgentState = "idle"    // member waiting for a task
	AgentDone    AgentState = "done"
)

type AgentStatusPayload struct {
	State AgentState `json:"state"`
}

type MessageKind string

const (
	MsgTask    MessageKind = "task"    // leader → member assignment
	MsgReport  MessageKind = "report"  // member's result for a task
	MsgMessage MessageKind = "message" // free-form message
	MsgSystem  MessageKind = "system"  // platform notice (e.g. member failed)
	MsgBlocker MessageKind = "blocker" // member → leader: cannot go on without something
	MsgAsk     MessageKind = "ask"     // leader → Commander: a request for a decision, the run goes on
	MsgAnswer  MessageKind = "answer"  // Commander → leader: the answer to a request
)

type MessageSentPayload struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Messages between teams of one mission: the runs involved, the
	// anonymous handles agents see, and real names for people.
	FromRun     string      `json:"from_run,omitempty"`
	ToRun       string      `json:"to_run,omitempty"`
	FromHandle  string      `json:"from_handle,omitempty"`
	ToHandle    string      `json:"to_handle,omitempty"`
	FromLabel   string      `json:"from_label,omitempty"`
	ToLabel     string      `json:"to_label,omitempty"`
	Kind        MessageKind `json:"kind"`
	Text        string      `json:"text"`
	MilestoneID string      `json:"milestone_id,omitempty"`
}

type NoteAddedPayload struct {
	Note Note `json:"note"`
}

type MilestonesPlannedPayload struct {
	Milestones []Milestone `json:"milestones"`
}

type ProgressUpdatedPayload struct {
	Milestone Milestone `json:"milestone"`
	By        string    `json:"by"`
}

type ReportSubmittedPayload struct {
	Report TeamReport `json:"report"`
	By     string     `json:"by"`
}

// TeamAgent describes an agent taking part in a run (sent in agent.started).
type TeamAgent struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Role     AgentRole `json:"role"`
	Endpoint string    `json:"endpoint"`
	Model    string    `json:"model"`
	Duty     string    `json:"duty,omitempty"`
}

// MissionMessage is a message between participants of a mission.
type MissionMessage struct {
	ID      int64              `json:"id"`
	TS      time.Time          `json:"ts"`
	Message MessageSentPayload `json:"message"`
}

// FileOrigin says where a file of a team's shared directory last came from.
type FileOrigin struct {
	Path     string    `json:"path"`               // as in the run's file tree: nas/…
	Agent    string    `json:"agent"`              // agent ID
	How      string    `json:"how"`                // written (a file tool) | command | mixed | imported
	Computer string    `json:"computer,omitempty"` // remote computer of a remote command; imported: the task it came from
	At       time.Time `json:"at"`
}
