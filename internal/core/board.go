package core

import "time"

// NoteKind classifies a whiteboard item, like on a detective's board.
type NoteKind string

const (
	NoteClue      NoteKind = "clue"      // a fact found in a source
	NoteInference NoteKind = "inference" // a conclusion drawn from other notes
	NoteQuestion  NoteKind = "question"  // an open doubt or something to check
	// NoteDecision is a choice the team made (context, decision, consequences),
	// as an architecture decision record: it is superseded, not deleted.
	NoteDecision NoteKind = "decision"
)

// NoteStatus is set by the team leader when reviewing an item.
type NoteStatus string

const (
	NoteOpen     NoteStatus = "open"
	NoteVerified NoteStatus = "verified"
	NoteDisputed NoteStatus = "disputed"
	NoteRejected NoteStatus = "rejected" // ruled out
)

// Mission is one dispatch: a single run, one team, or several teams
// competing on the same question. Its whiteboards stay private to each
// team until the mission is finished; then they form the knowledge base.
type Mission struct {
	ID             string     `json:"id"`
	ProjectID      string     `json:"project_id"`
	CreatedAt      time.Time  `json:"created_at"`
	Title          string     `json:"title"` // the full task as dispatched
	Label          string     `json:"label"` // short title for lists; "" until written
	Kind           string     `json:"kind"`  // solo | team | contest
	Mode           string     `json:"mode"`  // how the teams work together (MissionMode)
	ConversationID string     `json:"conversation_id,omitempty"`
	UseKB          bool       `json:"use_kb"` // its agents may search the knowledge base
	Dispatched     bool       `json:"dispatched"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	// Acceptance: what "done" means, written at dispatch; each team's
	// report answers every criterion and the platform checks the evidence.
	Acceptance []string `json:"acceptance,omitempty"`
	// AcceptanceBy: who wrote them (00038): user, commander (drafted, then
	// confirmed by the user), team (set by the team itself), or "".
	AcceptanceBy string `json:"acceptance_by,omitempty"`
	// BudgetMinutes: how much time the work is worth; the team is told and
	// reminded to wrap up when it is spent. 0 = the platform's run limit.
	BudgetMinutes int `json:"budget_minutes,omitempty"`
	// NoteFields: the fields whiteboard notes of this mission may fill in,
	// set at dispatch for the kind of work (company research: entity,
	// registration number, source type; operations: host, service…). The
	// platform checks only that a note uses these names, not what they say.
	NoteFields []string `json:"note_fields,omitempty"`
}

// MissionMode is how the teams of a mission work together.
type MissionMode = string

const (
	ModeSingle  MissionMode = ""        // one team or one agent
	ModeContest MissionMode = "contest" // same question, teams cannot see each other
	ModeCollab  MissionMode = "collab"  // same question, shared boards and messages
	ModeSplit   MissionMode = "split"   // each team takes a part, shared boards and messages
	ModeReview  MissionMode = "review"  // targets finish, reviewers challenge, targets respond
)

// OpenMode reports whether teams of a mission may read each other's boards
// and message each other while they work.
func OpenMode(m MissionMode) bool { return m == ModeCollab || m == ModeSplit }

// Run stages in a review mission.
const (
	StageTarget   = "target"
	StageReview   = "review"
	StageResponse = "response"
)

// Memo is a private note an agent keeps for itself during one run.
type Memo struct {
	ID        string    `json:"id"`
	RunID     string    `json:"run_id"`
	AgentID   string    `json:"agent_id"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

// KBEntry is an archived whiteboard note with its context.
type KBEntry struct {
	Note         Note       `json:"note"`
	TeamName     string     `json:"team_name"`
	MissionID    string     `json:"mission_id"`
	MissionTitle string     `json:"mission_title"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	Sources      []KBSource `json:"sources"`
}

type KBSource struct {
	URL   string `json:"url"`
	Title string `json:"title"`
}

const (
	EvNoteReviewed EventType = "note.reviewed"
	EvMemoWritten  EventType = "memo.written"
)

type NoteReviewedPayload struct {
	Note Note `json:"note"`
}

type MemoWrittenPayload struct {
	Memo Memo `json:"memo"`
}

// ArchivedRun is a team run of a finished mission (its NAS files are in
// the knowledge base).
type ArchivedRun struct {
	RunID        string `json:"run_id"`
	TeamName     string `json:"team_name"`
	MissionTitle string `json:"mission_title"`
}
