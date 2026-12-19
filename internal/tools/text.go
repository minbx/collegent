package tools

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// ClipLine puts s on one line and cuts it to n characters ("…" marks the cut).
func ClipLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// UnsafeName matches what a file name should not contain.
var UnsafeName = regexp.MustCompile(`[^\p{L}\p{N}._-]+`)

// SafeFileName is the last element of name, made safe for a file name; the
// i-th file without a usable name is file-<i+1>.
func SafeFileName(name string, i int) string {
	base := strings.Trim(UnsafeName.ReplaceAllString(path.Base(name), "_"), "._")
	if base == "" {
		base = fmt.Sprintf("file-%d", i+1)
	}
	if r := []rune(base); len(r) > 80 {
		base = string(r[len(r)-80:])
	}
	return base
}

// ClipRunes keeps the first n runes of s.
func ClipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
