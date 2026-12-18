package core

import "time"

// ProgressSnapshot is the record of where a run stopped: what it got done,
// what it was doing when it was cut off, what it was stuck on, what the agent
// that carries on should do next, and which files it produced.
//
// One is written when a run ends abnormally (exhausted, cancelled, failed,
// paused). A run that succeeded keeps none: its report already says what was
// done. The snapshot is assembled by rules from what the run left behind —
// its event log, its error and its files — never by calling a model, so a
// snapshot costs nothing and can be rebuilt at any time.
type ProgressSnapshot struct {
	Status    RunStatus `json:"status"`
	TurnsUsed int       `json:"turns_used"`
	// InterruptedAt is when the snapshot was taken: the run's ending.
	InterruptedAt time.Time `json:"interrupted_at"`

	// Done is what the run finished, oldest first, at most ten short lines.
	Done []string `json:"done"`
	// InProgress is what it was doing when it was cut off.
	InProgress []string `json:"in_progress"`
	// Blocked is why it could not go on: a failed tool call, the run's error.
	Blocked []string `json:"blocked"`
	// NextSteps is worked out from the lines above, never invented.
	NextSteps []string `json:"next_steps"`
	// Artifacts is the files it wrote or downloaded, plus what is on its NAS.
	Artifacts []string `json:"artifacts"`

	// Summary is one line for a list: "已运行 50 回合，最后：…，产出 3 个文件".
	Summary string `json:"summary"`
	// Assembled is false when the rules found no tool call to work from (for
	// instance a run cut off in its first turn): the snapshot then only knows
	// the status and the error, and says so instead of guessing.
	Assembled bool   `json:"assembled"`
	Note      string `json:"note,omitempty"`
}
