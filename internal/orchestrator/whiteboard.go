package orchestrator

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/minbx/collegent/internal/core"
)

// The whiteboard as a general tool (design: 白板改造：从调研专用到通用).
//
// A fixed core the platform checks, whatever the work: the kind of item
// (observation, inference, question, decision), what it rests on (web
// sources, commands this run ran, files on the team NAS, other notes), its
// links (answers a question, supersedes a note) and the leader's review. On
// top, a shape that depends on the task: free tags, and the mission's note
// fields, set at dispatch (company research: entity, registration number,
// source type; operations: host, service, rollback). The platform checks
// only that a note uses those field names, never what the values say.
//
// The split follows blackboard systems (Hearsay-II: a general framework whose
// levels are set by the domain), STIX 2.1 (extensions add objects and
// properties but "MUST NOT be used to redefine existing standardized
// objects or properties") and Wikidata (a fixed statement structure; new
// properties are approved before they are used).

const (
	maxNoteTags      = 8
	maxNoteTagRunes  = 40
	maxNoteFields    = 10
	maxFieldName     = 30
	maxFieldValue    = 300
	maxOpenQuestions = 20
)

// cleanNoteFields tidies the field names a mission's notes may fill in.
func cleanNoteFields(in []string) ([]string, error) {
	var out []string
	for _, f := range in {
		f = strings.TrimSpace(f)
		if f == "" || slices.Contains(out, f) {
			continue
		}
		if len([]rune(f)) > maxFieldName {
			return nil, fmt.Errorf("note field name too long (max %d characters): %s", maxFieldName, f)
		}
		out = append(out, f)
	}
	if len(out) > maxNoteFields {
		return nil, fmt.Errorf("at most %d note fields", maxNoteFields)
	}
	return out, nil
}

func cleanTags(in []string) ([]string, error) {
	out := []string{}
	for _, t := range in {
		t = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "#"))
		if t == "" || slices.Contains(out, t) {
			continue
		}
		if len([]rune(t)) > maxNoteTagRunes {
			return nil, fmt.Errorf("tag too long (max %d characters): %s", maxNoteTagRunes, t)
		}
		out = append(out, t)
	}
	if len(out) > maxNoteTags {
		return nil, fmt.Errorf("at most %d tags per note", maxNoteTags)
	}
	return out, nil
}

// cleanFields checks a note's field values against the mission's fields.
func cleanFields(in map[string]string, allowed []string) (map[string]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(allowed) == 0 {
		return nil, errors.New("this task defines no note fields; leave fields empty and use tags for labels")
	}
	out := map[string]string{}
	var unknown []string
	for k, v := range in {
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if !slices.Contains(allowed, k) {
			unknown = append(unknown, k)
			continue
		}
		if r := []rune(v); len(r) > maxFieldValue {
			v = string(r[:maxFieldValue])
		}
		out[k] = v
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return nil, fmt.Errorf("unknown note field(s) %s; this task's fields are: %s (anything else goes in tags or content)",
			strings.Join(unknown, ", "), strings.Join(allowed, ", "))
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// noteHasDirectEvidence: the note cites something the platform recorded
// and checked when it was posted.
func noteHasDirectEvidence(n core.Note) bool {
	return len(n.SourceIDs)+len(n.Commands)+len(n.Files) > 0
}

// noteLive: neither ruled out nor replaced by another note.
func noteLive(n core.Note) bool {
	return n.Status != core.NoteRejected && n.SupersededBy == ""
}

// noteIsEvidence reports whether a note can stand as milestone evidence: it
// rests on something the platform checked — its own sources, commands or
// files, or, for an inference or decision, a live note that does. A review
// alone is no longer enough: when only web sources could be cited, work on
// files and commands had nothing else, so a verified note counted on the
// leader's word. On the test copy that let 53 clues with no evidence at all
// count; now such a note shows as verified without evidence.
func noteIsEvidence(n core.Note, byID func(string) (core.Note, bool)) bool {
	if !noteLive(n) {
		return false
	}
	if noteHasDirectEvidence(n) {
		return true
	}
	if (n.Kind == core.NoteInference || n.Kind == core.NoteDecision) && byID != nil {
		for _, id := range n.BasedOn {
			if b, ok := byID(id); ok && noteLive(b) && noteHasDirectEvidence(b) {
				return true
			}
		}
	}
	return false
}

// noteByID is the lookup noteIsEvidence takes. Call with t.mu held.
func (t *teamRun) noteByID(id string) (core.Note, bool) {
	n, ok := t.notes[id]
	return n, ok
}

// openQuestions lists the question notes nobody answered, ruled out or
// replaced: the report carries them, so a doubt raised on the board is not
// lost. On the test copy 18 of 21 questions were never dealt with. Call with
// t.mu held.
func (t *teamRun) openQuestions() []string {
	answered := map[string]bool{}
	for _, n := range t.notes {
		if n.Answers != "" && n.Status != core.NoteRejected {
			answered[n.Answers] = true
		}
	}
	var out []string
	for _, n := range t.sortedNotes() {
		if n.Kind != core.NoteQuestion || !noteLive(n) || answered[n.ID] {
			continue
		}
		out = append(out, n.Ref+"："+clipLine(n.Content, 160))
		if len(out) == maxOpenQuestions {
			break
		}
	}
	return out
}

// noteAddHelp is the note_add description; it names the task's fields.
func noteAddHelp(fields []string, leader bool) string {
	var b strings.Builder
	if leader {
		b.WriteString("Post a decision on the team's whiteboard: a choice the team made (context, decision, consequences), e.g. which approach to take or what to leave out. " +
			"Observations, inferences and questions are posted by members. To change a decision, post a new one with supersedes; the old one stays, marked as replaced. ")
	} else {
		b.WriteString("Post an item on the team's whiteboard, which only your team can see while the mission runs. ")
	}
	b.WriteString("Put what it rests on in evidence, one reference per item: a web source_id from web_fetch, a command number from your command results (c123), a file on the team NAS (/nas/report.md) or another note (n4). " +
		"The platform checks each one when the note is posted. Only notes with checked evidence (or inferences built on such notes) count for milestones; " +
		"a note without any shows as \"verified without evidence\" even if the leader verifies it. ")
	if !leader {
		b.WriteString("To answer an open question on the board, set answers to its reference. ")
	}
	if len(fields) > 0 {
		b.WriteString("This task's note fields (fill those that apply, in fields): " + strings.Join(fields, ", ") + ". ")
	}
	b.WriteString("Returns the note's reference (n1, n2…).")
	return b.String()
}
