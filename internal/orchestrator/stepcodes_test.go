package orchestrator

import (
	"encoding/json"
	"testing"

	"github.com/minbx/collegent/internal/core"
)

func TestStepCodes(t *testing.T) {
	cases := []struct {
		name, cmd, out string
		ok             bool
		codes          map[string]int
	}{
		{ // run 01a1d4d6, c27258: each step's code saved and printed
			name: "saved and printed",
			cmd: "sha256sum /nas/index.html; python /nas/tests/browser-test.py > /nas/tests/browser-run.txt 2>&1; a=$?; " +
				"python /nas/tests/extra-test.py > /nas/tests/extra-run.txt 2>&1; b=$?; python /nas/tests/audio-integration.py > /nas/tests/audio-integration.log 2>&1; c=$?; " +
				"sha256sum /nas/index.html; echo MAIN=$a EXTRA=$b AUDIO=$c; tail -3 /nas/tests/browser-run.txt; head -2 /nas/tests/extra-run.txt",
			out:   "4da6  /nas/index.html\n4da6  /nas/index.html\nMAIN=0 EXTRA=0 AUDIO=0\nexternal refs []\n",
			ok:    true,
			codes: map[string]int{"MAIN": 0, "EXTRA": 0, "AUDIO": 0},
		},
		{ // c27222: one saved code, printed as EXIT
			name:  "one step",
			cmd:   "python /nas/tests/audio-integration.py > /nas/tests/audio-integration.log 2>&1; rc=$?; cat /nas/tests/audio-integration.log; echo EXIT=$rc; sha256sum /nas/index.html",
			out:   "ok\nEXIT=0\nabc  /nas/index.html\n",
			ok:    true,
			codes: map[string]int{"EXIT": 0},
		},
		{
			name:  "a step failed",
			cmd:   "python a.py; a=$?\npython b.py; b=$?\necho \"A=$a B=$b\"",
			out:   "A=0 B=1\n",
			ok:    true,
			codes: map[string]int{"A": 0, "B": 1},
		},
		{
			name:  "pipe saved with PIPESTATUS",
			cmd:   "node t.cjs | tee t.log; rc=${PIPESTATUS[0]}; echo RC=$rc",
			out:   "# pass 3\nRC=0\n",
			ok:    true,
			codes: map[string]int{"RC": 0},
		},
		{name: "pipe saved with $? is tee's code", cmd: "node t.cjs | tee t.log; rc=$?; echo RC=$rc", out: "RC=0\n"},
		{name: "a step not saved", cmd: "python a.py; python b.py; b=$?; echo B=$b", out: "B=0\n"},
		{name: "saved but not printed", cmd: "python a.py; a=$?; python b.py", out: ""},
		{name: "printed without a label", cmd: "python a.py; a=$?; echo $a; python b.py", out: "0\n"},
		{name: "label missing from output", cmd: "python a.py; a=$?; echo MAIN=$a > log; python b.py", out: ""},
		{name: "unsaved pipe at the end", cmd: "python a.py; a=$?; echo A=$a; python b.py | tee x", out: "A=0\n"},
		{name: "loop", cmd: "for f in *.py; do python $f; done; rc=$?; echo RC=$rc", out: "RC=0\n"},
		{name: "or", cmd: "python a.py || true; a=$?; echo A=$a", out: "A=0\n"},
		{name: "nothing saved", cmd: "sha256sum x; python /nas/tests/browser-test.py", out: "abc x\n"},
		{ // run 01a1d52f…, c29866: the code printed straight away
			name:  "printed at once",
			cmd:   `cd /nas/验证/final && python3 test_e2e.py; echo "EXIT_CODE=$?"`,
			out:   "OVERALL: PASS (10/10 步通过)\nEXIT_CODE=0\n",
			ok:    true,
			codes: map[string]int{"EXIT_CODE": 0},
		},
		{
			name:  "printed at once, failed",
			cmd:   "python3 a.py; echo \"A=$?\"; python3 b.py; echo B=$?",
			out:   "A=0\nB=3\n",
			ok:    true,
			codes: map[string]int{"A": 0, "B": 3},
		},
		{name: "printed without a label at once", cmd: "python3 a.py; echo $?; python3 b.py", out: "0\n"},
		{name: "pipe printed with $?", cmd: "node t.cjs | tee t.log; echo \"RC=$?\"", out: "RC=0\n"},
		{name: "semicolon inside quotes", cmd: "python3 a.py \"x;y\"; echo \"A=$?\"", out: "A=0\n", ok: true, codes: map[string]int{"A": 0}},
	}
	for _, c := range cases {
		codes, ok := stepCodes(c.cmd, c.out)
		if ok != c.ok {
			t.Errorf("%s: ok=%v, want %v (codes %v)", c.name, ok, c.ok, codes)
			continue
		}
		if ok && len(codes) != len(c.codes) {
			t.Errorf("%s: codes %v, want %v", c.name, codes, c.codes)
		}
		for k, v := range c.codes {
			if codes[k] != v {
				t.Errorf("%s: %s=%d, want %d", c.name, k, codes[k], v)
			}
		}
	}
}

func TestCommandRecordStepCodes(t *testing.T) {
	rec := func(cmd, stdout string) cmdRecord {
		in, _ := json.Marshal(map[string]string{"command": cmd})
		out, _ := json.Marshal(map[string]any{"exit_code": 0, "stdout": stdout})
		return commandRecord("member-1", 7, core.ToolCall{Name: "sandbox_run", Input: in}, string(out), false)
	}
	good := rec("python a.py > a.log 2>&1; a=$?; python b.py; b=$?; echo MAIN=$a EXTRA=$b", "MAIN=0 EXTRA=0\n")
	if !good.proves() || good.LastStep || good.outcome() != "退出码 0（分步退出码：EXTRA=0 MAIN=0）" {
		t.Fatalf("saved codes not taken: %+v %q", good, good.outcome())
	}
	bad := rec("python a.py; a=$?; python b.py; b=$?; echo MAIN=$a EXTRA=$b", "MAIN=0 EXTRA=2\n")
	if bad.ok() || bad.proves() || bad.outcome() != "退出码 0，但记下的分步退出码有失败：EXTRA=2" {
		t.Fatalf("a failed step passed: %+v %q", bad, bad.outcome())
	}
	plain := rec("sha256sum x; python t.py", "abc x\n")
	if plain.proves() || !plain.LastStep {
		t.Fatalf("unsaved steps proved: %+v", plain)
	}
}
