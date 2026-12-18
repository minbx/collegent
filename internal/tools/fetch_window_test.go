package tools

import (
	"strings"
	"testing"
)

func TestWindow(t *testing.T) {
	text := []rune(strings.Repeat("前言。", 400) + "15.5.11. 410 Gone 正文" + strings.Repeat("后文。", 400))
	at := strings.Index(string(text), "15.5.11")
	atRunes := len([]rune(string(text)[:at]))

	// find jumps to just before the first match, at most max characters
	start, end, ok := window(text, 0, "15.5.11", 1000)
	if !ok || start != atRunes-findBefore || end != start+1000 {
		t.Fatalf("find: start %d end %d ok %v, want start %d", start, end, ok, atRunes-findBefore)
	}
	if !strings.Contains(string(text[start:end]), "410 Gone") {
		t.Fatal("find: the passage itself is not in the window")
	}
	// case does not matter
	if s, _, ok := window(text, 0, "410 GONE", 1000); !ok || s > atRunes {
		t.Fatalf("case-insensitive find: start %d ok %v", s, ok)
	}
	// not found
	if _, _, ok := window(text, 0, "15.5.99", 1000); ok {
		t.Fatal("a missing phrase was reported as found")
	}
	// offset pages through; past the end is the end
	if s, e, _ := window(text, 1000, "", 500); s != 1000 || e != 1500 {
		t.Fatalf("offset: %d-%d", s, e)
	}
	if s, e, _ := window(text, 1<<20, "", 500); s != len(text) || e != len(text) {
		t.Fatalf("offset past the end: %d-%d", s, e)
	}
	// a match near the start does not go negative
	if s, _, _ := window(text, 0, "前言", 100); s != 0 {
		t.Fatalf("match at the start: %d", s)
	}
}
