package orchestrator

import (
	"regexp"
	"strconv"
	"strings"
)

// A rough reading of the shell commands agents run, enough to tell the
// receipts and file origins two things the exit code alone hides:
//
//   - whether the command ran programs besides writing text itself
//     (`{ echo header; forge test; } > log` holds real output; a file
//     filled only by echo or a heredoc does not);
//   - whether the exit code stands for the whole command: in
//     `forge test | head` or a multi-line script it is the last step's.
//
// It is a heuristic, not a parser; it errs towards "can't tell".

// shellSkeleton drops heredoc bodies and the contents of quoted strings,
// leaving the structure (separators, redirections, command words).
func shellSkeleton(cmd string) string {
	lines := strings.Split(cmd, "\n")
	var keep []string
	end := ""
	for _, l := range lines {
		if end != "" {
			if strings.TrimSpace(l) == end {
				end = ""
			}
			continue
		}
		keep = append(keep, l)
		if m := heredocStart.FindStringSubmatch(l); m != nil {
			end = m[1]
		}
	}
	s := strings.Join(keep, "\n")
	var b strings.Builder
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
				b.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

var (
	heredocStart = regexp.MustCompile(`<<-?\s*['"]?(\w+)['"]?`)
	// statement boundaries: newlines, ; & && || | ( ) { } $( and backticks
	stmtSplit = regexp.MustCompile("\n|;|&&|\\|\\||\\||&|\\(|\\)|\\{|\\}|`")
	assignRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// textTools only move or show text; running them alone produces no
// program output of its own.
var textTools = map[string]bool{
	"echo": true, "printf": true, "cat": true, "cd": true, "mkdir": true, "ls": true, "export": true, "set": true,
	"unset": true, "true": true, "false": true, "test": true, "[": true, "[[": true, "]]": true, "date": true, "hostname": true,
	"whoami": true, "pwd": true, "sha256sum": true, "md5sum": true, "cut": true, "stat": true, "wc": true, "head": true,
	"tail": true, "basename": true, "dirname": true, "rm": true, "cp": true, "mv": true, "tee": true, "touch": true,
	"chmod": true, "sleep": true, "exit": true, "return": true, "local": true, "read": true, "sort": true, "uniq": true,
	"tr": true, "sed": true, "grep": true, "awk": true, "find": true, "ln": true, ":": true, "column": true, "xxd": true,
	"if": true, "then": true, "else": true, "elif": true, "fi": true, "for": true, "while": true, "until": true, "do": true,
	"done": true, "case": true, "esac": true, "in": true, "function": true, "!": true,
}

// wrappers run the command that follows them.
var wrappers = map[string]bool{"timeout": true, "env": true, "nice": true, "nohup": true, "time": true, "command": true, "exec": true, "sudo": true}

// runsPrograms reports whether the command runs anything besides text tools.
func runsPrograms(cmd string) bool {
	for _, st := range stmtSplit.Split(shellSkeleton(cmd), -1) {
		words := strings.Fields(st)
		for len(words) > 0 {
			w := words[0]
			switch {
			case strings.HasPrefix(w, "#"):
				words = nil
			case assignRe.MatchString(w), strings.HasPrefix(w, "$"), strings.HasPrefix(w, "-"), strings.Contains(w, ">"), strings.Contains(w, "<"):
				words = words[1:]
			case wrappers[w]:
				words = words[1:]
				if w == "timeout" && len(words) > 0 {
					if _, err := strconv.ParseFloat(strings.TrimRight(words[0], "smhd"), 64); err == nil {
						words = words[1:]
					}
				}
			default:
				name := w[strings.LastIndex(w, "/")+1:]
				if name != "" && !textTools[name] && name != `"` && name != `'` {
					return true
				}
				words = nil
			}
		}
	}
	return false
}

// lastStepOnly reports whether the command's exit code may stand for its
// last step only: a pipe, or several statements one after another (an
// && chain does stop at the first failure, so it is fine), unless set -e
// (and, for pipes, pipefail) is on.
func lastStepOnly(cmd string) bool {
	sk := shellSkeleton(cmd)
	errexit := setErrexit.MatchString(sk)
	pipefail := strings.Contains(sk, "pipefail")
	if pipeRe.MatchString(sk) && !pipefail {
		return true
	}
	if errexit {
		return false
	}
	n := 0
	for _, st := range regexp.MustCompile("\n|;").Split(sk, -1) {
		st = strings.TrimSpace(st)
		if st != "" && !strings.HasPrefix(st, "#") {
			n++
		}
	}
	return n > 1 || strings.Contains(sk, "||")
}

var (
	pipeRe     = regexp.MustCompile(`[^|]\|[^|]`)
	setErrexit = regexp.MustCompile(`\bset\s+-[a-z]*e`)
)

// testSummary is what a test runner said about its results.
type testSummary struct {
	Runner         string
	Passed, Failed int
}

var (
	forgeSuite  = regexp.MustCompile(`Suite result: \w+\. (\d+) passed; (\d+) failed`)
	cargoResult = regexp.MustCompile(`test result: \w+\. (\d+) passed; (\d+) failed`)
	pytestLine  = regexp.MustCompile(`(?m)^=+ (.*\d+ (?:passed|failed|error).*) in [\d.]+s`)
	pytestPart  = regexp.MustCompile(`(\d+) (passed|failed|errors?)`)
	goOK        = regexp.MustCompile(`(?m)^ok\s+\S+\s+(?:[\d.]+s|\(cached\))`)
	goFail      = regexp.MustCompile(`(?m)^FAIL\s+\S+\s+[\d.]+s`)
	jestTests   = regexp.MustCompile(`Tests:\s+(?:(\d+) failed, )?(?:\d+ skipped, )?(\d+) passed`)
	vitestTests = regexp.MustCompile(`Tests\s+(?:(\d+) failed \| )?(\d+) passed`)
	nodeTests   = regexp.MustCompile(`(?m)^# pass (\d+)\s*\n# fail (\d+)`)
)

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

// readTests finds a test runner's summary in a command's output.
func readTests(out string) *testSummary {
	sum := func(runner string, ms [][]string, pi, fi int) *testSummary {
		if len(ms) == 0 {
			return nil
		}
		t := &testSummary{Runner: runner}
		for _, m := range ms {
			t.Passed += atoi(m[pi])
			t.Failed += atoi(m[fi])
		}
		return t
	}
	if t := sum("forge", forgeSuite.FindAllStringSubmatch(out, -1), 1, 2); t != nil {
		return t
	}
	if t := sum("cargo", cargoResult.FindAllStringSubmatch(out, -1), 1, 2); t != nil {
		return t
	}
	if ls := pytestLine.FindAllStringSubmatch(out, -1); len(ls) > 0 {
		t := &testSummary{Runner: "pytest"}
		for _, p := range pytestPart.FindAllStringSubmatch(ls[len(ls)-1][1], -1) {
			if p[2] == "passed" {
				t.Passed += atoi(p[1])
			} else {
				t.Failed += atoi(p[1])
			}
		}
		return t
	}
	if ms := jestTests.FindAllStringSubmatch(out, -1); len(ms) > 0 {
		m := ms[len(ms)-1]
		return &testSummary{Runner: "jest", Passed: atoi(m[2]), Failed: atoi(m[1])}
	}
	if ms := vitestTests.FindAllStringSubmatch(out, -1); len(ms) > 0 {
		m := ms[len(ms)-1]
		return &testSummary{Runner: "vitest", Passed: atoi(m[2]), Failed: atoi(m[1])}
	}
	if ms := nodeTests.FindAllStringSubmatch(out, -1); len(ms) > 0 {
		m := ms[len(ms)-1]
		return &testSummary{Runner: "node --test", Passed: atoi(m[1]), Failed: atoi(m[2])}
	}
	ok, fail := len(goOK.FindAllString(out, -1)), len(goFail.FindAllString(out, -1))
	if ok+fail > 0 {
		return &testSummary{Runner: "go test（按包）", Passed: ok, Failed: fail}
	}
	return nil
}

// Recorded step exit codes. A script can prove each step of a multi-step
// command itself: right after a step it saves the step's exit code
// (`a=$?`, or `a=${PIPESTATUS[0]}` after a pipe), and later prints it with
// a label (`echo MAIN=$a`). When every step that matters was saved and
// printed, the printed codes stand for the steps.

var (
	captureStep  = regexp.MustCompile(`^(\w+)=(\$\?|\$\{PIPESTATUS\[0\]\})$`)
	labelledVar  = regexp.MustCompile(`(\w+)=\$\{?(\w+)\}?`)
	controlWords = map[string]bool{"for": true, "while": true, "until": true, "if": true, "then": true, "else": true, "elif": true,
		"fi": true, "do": true, "done": true, "case": true, "esac": true, "{": true, "}": true, "(": true, ")": true, "function": true}
	// Steps that only show or record something; their own exit code is
	// not what the evidence rests on.
	observerWords = map[string]bool{"echo": true, "printf": true, "cat": true, "head": true, "tail": true, "wc": true,
		"sha256sum": true, "sha1sum": true, "md5sum": true, "ls": true, "date": true, "pwd": true, "true": true, ":": true,
		"stat": true, "du": true, "file": true}
)

// rawSteps splits a command into its top-level statements (at newlines and
// semicolons outside quotes), with quotes kept and heredoc bodies dropped.
func rawSteps(cmd string) []string {
	var lines []string
	end := ""
	for _, l := range strings.Split(cmd, "\n") {
		if end != "" {
			if strings.TrimSpace(l) == end {
				end = ""
			}
			continue
		}
		lines = append(lines, l)
		if m := heredocStart.FindStringSubmatch(l); m != nil {
			end = m[1]
		}
	}
	var steps []string
	var b strings.Builder
	var quote rune
	flush := func() {
		if st := strings.TrimSpace(b.String()); st != "" && !strings.HasPrefix(st, "#") {
			steps = append(steps, st)
		}
		b.Reset()
	}
	for _, r := range strings.Join(lines, "\n") {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ';' || r == '\n':
			flush()
			continue
		}
		b.WriteRune(r)
	}
	flush()
	return steps
}

var printedCode = regexp.MustCompile(`(\w+)=(\$\?|\$\{PIPESTATUS\[0\]\})`)

// capture says how a step records the previous step's exit code: saved in
// a variable (`a=$?`) or printed at once with a label (`echo "EXIT=$?"`).
// pipe: it reads ${PIPESTATUS[0]} (the first stage of a pipe).
func capture(raw string) (name string, printed, pipe, ok bool) {
	sk := strings.TrimSpace(shellSkeleton(raw))
	if m := captureStep.FindStringSubmatch(sk); m != nil {
		return m[1], false, m[2] != "$?", true
	}
	if f := strings.Fields(sk); len(f) > 0 && (f[0] == "echo" || f[0] == "printf") {
		if m := printedCode.FindStringSubmatch(raw); m != nil {
			return m[1], true, m[2] != "$?", true
		}
	}
	return "", false, false, false
}

// stepCodes reads the step codes a command recorded and printed. ok is
// false when it cannot tell (a step that matters was not recorded right
// after it ran, a saved code was not printed, or the script has loops or
// branches); codes maps each printed label to the code it showed.
func stepCodes(cmd, out string) (codes map[string]int, ok bool) {
	steps := rawSteps(cmd)
	saved := map[string]bool{}  // variables holding a step's code
	labels := map[string]bool{} // labels printed with a step's code
	for i, raw := range steps {
		st := strings.TrimSpace(shellSkeleton(raw))
		f := strings.Fields(st)
		if len(f) == 0 {
			continue
		}
		first := f[0]
		if controlWords[first] || strings.HasPrefix(first, "(") || strings.HasPrefix(first, "{") || strings.Contains(st, "||") {
			return nil, false
		}
		if name, printed, _, ok := capture(raw); ok {
			if printed {
				labels[name] = true
			} else {
				saved[name] = true
			}
			continue
		}
		if observerWords[first] || (strings.Contains(first, "=") && len(f) == 1) {
			continue // shows something, or a plain assignment
		}
		piped := pipeRe.MatchString(st)
		last := i == len(steps)-1
		recorded, viaPipe := false, false
		if !last {
			_, _, viaPipe, recorded = capture(steps[i+1])
		}
		switch {
		case recorded && (!piped || viaPipe):
			// recorded right after it ran (after a pipe: the first stage's code)
		case last && !piped:
			// the command's own exit code is this step's
		default:
			return nil, false
		}
	}
	if len(saved)+len(labels) == 0 {
		return nil, false
	}
	// Each saved code must be printed with a label.
	for _, m := range labelledVar.FindAllStringSubmatch(cmd, -1) {
		if saved[m[2]] {
			labels[m[1]] = true
			delete(saved, m[2])
		}
	}
	if len(saved) > 0 {
		return nil, false
	}
	codes = map[string]int{}
	for l := range labels {
		ms := regexp.MustCompile(`\b`+regexp.QuoteMeta(l)+`=(\d+)\b`).FindAllStringSubmatch(out, -1)
		if len(ms) == 0 {
			return nil, false
		}
		codes[l] = atoi(ms[len(ms)-1][1])
	}
	return codes, true
}
