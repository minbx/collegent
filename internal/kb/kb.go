// Package kb searches the knowledge base: whiteboard notes of finished
// missions. Matching is done in Go so Chinese works without a database
// tokenizer: Latin words match as words, CJK text as character bigrams.
package kb

import (
	"slices"
	"strings"
	"unicode"

	"github.com/minbx/collegent/internal/core"
)

// Hit is a matching entry with its score (0-1, higher is better).
type Hit struct {
	Entry core.KBEntry
	Score float64
}

// tokens splits text into lower-case Latin/digit words and CJK bigrams
// (a lone CJK character is kept as a unigram).
func tokens(s string) []string {
	var out []string
	var word []rune
	var cjk []rune
	flushWord := func() {
		if len(word) >= 2 || len(word) == 1 && unicode.IsDigit(word[0]) {
			out = append(out, string(word))
		}
		word = word[:0]
	}
	flushCJK := func() {
		switch {
		case len(cjk) == 1:
			out = append(out, string(cjk))
		case len(cjk) > 1:
			for i := 0; i+1 < len(cjk); i++ {
				out = append(out, string(cjk[i:i+2]))
			}
		}
		cjk = cjk[:0]
	}
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r):
			flushWord()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return out
}

func set(ts []string) map[string]bool {
	m := make(map[string]bool, len(ts))
	for _, t := range ts {
		m[t] = true
	}
	return m
}

// Search ranks entries against the query and returns at most limit hits.
// A hit must match at least a third of the query's distinct tokens.
// Verified items rank a little higher, ruled-out ones lower.
func Search(entries []core.KBEntry, query string, limit int) []Hit {
	q := set(tokens(query))
	if len(q) == 0 {
		return nil
	}
	var hits []Hit
	for _, e := range entries {
		body := set(tokens(e.Note.Content))
		title := set(tokens(e.MissionTitle))
		var score float64
		for t := range q {
			switch {
			case body[t]:
				score += 1
			case title[t]:
				score += 0.4
			}
		}
		score /= float64(len(q))
		if score < 1.0/3 {
			continue
		}
		switch e.Note.Status {
		case core.NoteVerified:
			score *= 1.15
		case core.NoteRejected:
			score *= 0.6
		}
		hits = append(hits, Hit{Entry: e, Score: min(score, 1)})
	}
	slices.SortStableFunc(hits, func(a, b Hit) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		return b.Entry.Note.CreatedAt.Compare(a.Entry.Note.CreatedAt)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

// MatchSpans scores an entry by its best paragraph: each non-empty line of the
// body (a summary's lines are its paragraphs and bullets) is scored together
// with the title, and the best one wins, with that line as the excerpt.
// Matching paragraphs rather than only the opening (or the whole body at once)
// follows Lin 2009 (BMC Bioinformatics 10:46): paragraph-sized spans of full
// text retrieve better than abstracts, and a whole-body match lets words from
// unrelated lines add up to a false hit.
func MatchSpans(query, title, body string) (float64, string) {
	best, excerpt := Match(query, title)
	if best > 0 {
		excerpt = title
	}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if s, _ := Match(query, title+"\n"+line); s > best {
			best, excerpt = s, line
		}
	}
	if r := []rune(excerpt); len(r) > 200 {
		excerpt = string(r[:200]) + "…"
	}
	return best, excerpt
}

// Match scores how well text matches the query (the share of the query's
// tokens found in it, 0-1) and returns a short excerpt around the first
// matching token.
func Match(query, text string) (float64, string) {
	q := set(tokens(query))
	if len(q) == 0 {
		return 0, ""
	}
	body := set(tokens(text))
	hit := 0
	first := ""
	for t := range q {
		if body[t] {
			hit++
			if first == "" {
				first = t
			}
		}
	}
	if hit == 0 {
		return 0, ""
	}
	return float64(hit) / float64(len(q)), excerpt(text, first, 80)
}

// excerpt returns about 2*radius runes of text around the first
// case-insensitive occurrence of token.
func excerpt(text, token string, radius int) string {
	runes := []rune(text)
	lower := []rune(strings.ToLower(text))
	tok := []rune(token)
	at := 0
	for i := 0; i+len(tok) <= len(lower); i++ {
		if string(lower[i:i+len(tok)]) == token {
			at = i
			break
		}
	}
	from, to := max(0, at-radius), min(len(runes), at+len(tok)+radius)
	s := strings.Join(strings.Fields(string(runes[from:to])), " ")
	if from > 0 {
		s = "…" + s
	}
	if to < len(runes) {
		s += "…"
	}
	return s
}
