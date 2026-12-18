package api

// Unit test for the archived parameter of GET /api/kb/entries (00029). No
// database: it checks the three accepted values and that a typo is a 400 rather
// than a silently widened list.

import "testing"

func TestParseKBArchived(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", true}, // no parameter: the default (active shelf)
		{"active", "active", true},
		{"only", "only", true},  // archived only
		{"all", "all", true},    // both
		{" All ", "all", true},  // trimmed
		{"archived", "", false}, // not a name this endpoint knows
		{"ONLY", "only", true},  // case-insensitive, like the store
		{"1", "", false},
	}
	for _, c := range cases {
		got, ok := parseKBArchived(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("parseKBArchived(%q) = (%q, %v), want (%q, %v)", c.in, got, ok, c.want, c.ok)
			continue
		}
		t.Logf("ok: parseKBArchived(%q) = (%q, %v)", c.in, got, ok)
	}
}
