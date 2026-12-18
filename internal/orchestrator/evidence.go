package orchestrator

import (
	"strings"
	"unicode"

	"github.com/minbx/collegent/internal/core"
)

// What counts as milestone evidence: a note about the milestone that rests on
// something the platform checked (noteIsEvidence, whiteboard.go). Not any
// note is evidence: it must be about the milestone.

// noteBacksMilestone reports whether note n is evidence for milestone m.
// referenced means the leader named it in evidence_note_ids, which overrides
// the note's milestone tag (a note filed under another milestone can still be
// cited for this one).
func noteBacksMilestone(n core.Note, m core.Milestone, referenced bool, byID func(string) (core.Note, bool)) bool {
	if !noteIsEvidence(n, byID) {
		return false
	}
	if referenced {
		return true
	}
	return noteAboutMilestone(n, m)
}

// noteAboutMilestone ties a note to a milestone: tagged with it, naming it
// (m4) in the text, or — for untagged notes — matching enough of its title.
func noteAboutMilestone(n core.Note, m core.Milestone) bool {
	if n.MilestoneID != "" {
		return n.MilestoneID == m.ID
	}
	if mentionsMilestone(n.Content, m.ID) {
		return true
	}
	return titleMatchesNote(n.Content, m.Title)
}

// mentionsMilestone reports whether text names the milestone as a word (m4,
// not m40). Leaders often start notes with "m4 …".
func mentionsMilestone(text, id string) bool {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		return false
	}
	lower := strings.ToLower(text)
	for from := 0; from < len(lower); {
		j := strings.Index(lower[from:], id)
		if j < 0 {
			return false
		}
		j += from
		before, after := byte(' '), byte(' ')
		if j > 0 {
			before = lower[j-1]
		}
		if j+len(id) < len(lower) {
			after = lower[j+len(id)]
		}
		if !wordByte(before) && !wordByte(after) {
			return true
		}
		from = j + len(id)
	}
	return false
}

func wordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}

// titleStopwords are too common to tie a note to a milestone.
var titleStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "from": true,
	"this": true, "that": true, "not": true, "all": true, "any": true,
	"are": true, "was": true, "were": true, "you": true, "your": true,
	"can": true, "will": true, "may": true, "has": true, "have": true,
	"our": true, "its": true, "via": true, "use": true, "using": true,
	"new": true, "old": true, "per": true, "into": true, "one": true,
	"two": true, "out": true,
}

// titleMatchesNote reports whether a note covers enough of a milestone title
// to be about it: at least two distinctive Latin words (store, dbgen, build,
// vet…) or half of the title's Chinese bigrams. Only untagged notes get here;
// a note tagged with another milestone never matches.
func titleMatchesNote(content, title string) bool {
	content = strings.ToLower(content)
	var latin, bigrams []string
	var han, word []rune
	flushWord := func() {
		if len(word) == 0 {
			return
		}
		w := string(word)
		word = word[:0]
		if len(w) >= 3 && !titleStopwords[w] {
			latin = append(latin, w)
		}
	}
	flushHan := func() {
		if len(han) >= 2 {
			for i := 0; i+1 < len(han); i++ {
				bigrams = append(bigrams, string(han[i:i+2]))
			}
		}
		han = han[:0]
	}
	for _, r := range strings.ToLower(title) {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			han = append(han, r)
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			flushHan()
			word = append(word, r)
		default:
			flushHan()
			flushWord()
		}
	}
	flushHan()
	flushWord()
	hits := 0
	for _, w := range latin {
		if strings.Contains(content, w) {
			hits++
		}
	}
	if hits >= 2 {
		return true
	}
	if len(bigrams) >= 4 {
		h := 0
		for _, b := range bigrams {
			if strings.Contains(content, b) {
				h++
			}
		}
		if h*2 >= len(bigrams) {
			return true
		}
	}
	return false
}
