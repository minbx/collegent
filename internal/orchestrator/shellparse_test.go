package orchestrator

import "testing"

// The log member-1 kept in run 01a1d332: a header written with echo around
// a real forge run, the whole group redirected into the log.
const loggedForgeRun = `cd $WORKSPACE/uniswap-v2-swap-boundary
TS=$(date -u +%Y%m%dT%H%M%SZ)
LOG=$NAS/tests/logs/uniswapv2-swap-boundary-$TS.log
{
  echo "==================================================================="
  echo "forge        : $(forge --version | head -1)"
  echo "sha256 source: $(sha256sum contracts/UniswapV2Pair.sol | cut -d' ' -f1)  contracts/UniswapV2Pair.sol"
  echo "\$ forge test -vvv --match-path test/UniswapV2SwapBoundary.t.sol"
  forge test -vvv --match-path test/UniswapV2SwapBoundary.t.sol 2>&1
  RC=$?
  echo "forge test exit code: $RC"
} > $LOG 2>&1
echo "SAVED: $LOG"
cat $LOG`

func TestHowCommandsMadeTheirFiles(t *testing.T) {
	cases := []struct{ cmd, want string }{
		{loggedForgeRun, madeMixed},
		{`echo "[PASS] test_a() (gas: 123456)" > $NAS/tests/logs/run.log`, madeByHand},
		{"cat > $NAS/report.md <<'EOF'\n# 报告\nforge test 全部通过\nEOF", madeByHand},
		{"printf 'Ran 3 tests\\n' >> $NAS/log.txt; ls -la $NAS", madeByHand},
		{"forge test -vvv > $NAS/tests/logs/run.log 2>&1", madeByCommand},
		{"cd proj && timeout 300 forge test 2>&1 | tee $NAS/run.log", madeByCommand},
		{"python3 - <<'PY'\nopen('/nas/out.csv','w').write(compute())\nPY", madeMixed},
		{"timeout 60 python3 gen.py; echo done > $NAS/status", madeMixed},
	}
	for _, c := range cases {
		if got := howMade(c.cmd); got != c.want {
			t.Errorf("howMade(%q) = %s, want %s", c.cmd, got, c.want)
		}
	}
}

func TestExitCodeOfPipesAndScripts(t *testing.T) {
	cases := []struct {
		cmd  string
		last bool
	}{
		{"forge test -vvv", false},
		{"cd proj && forge build && forge test", false},
		{"forge test -vvv 2>&1 | head -50", true},
		{"forge build; forge test", true},
		{loggedForgeRun, true},
		{"set -e\ncd proj\nforge test", false},
		{"set -euo pipefail\nforge test | tee log", false},
		{"which solc || ls ~/.foundry/bin", true},
		{`echo "a | b; c"`, false},
	}
	for _, c := range cases {
		if got := lastStepOnly(c.cmd); got != c.last {
			t.Errorf("lastStepOnly(%q) = %v, want %v", c.cmd, got, c.last)
		}
	}
}

func TestReadTestSummaries(t *testing.T) {
	cases := []struct {
		out            string
		runner         string
		passed, failed int
	}{
		{"Ran 3 tests for test/A.t.sol:A\n[PASS] a()\nSuite result: ok. 3 passed; 0 failed; 0 skipped; finished in 7ms", "forge", 3, 0},
		{"Suite result: FAILED. 1 passed; 2 failed; 0 skipped\nSuite result: ok. 4 passed; 0 failed; 0 skipped", "forge", 5, 2},
		{"test result: ok. 12 passed; 0 failed; 0 ignored", "cargo", 12, 0},
		{"collected 5 items\n...\n===== 2 failed, 3 passed in 0.12s =====", "pytest", 3, 2},
		{"========= 7 passed in 1.03s =========", "pytest", 7, 0},
		{"ok  \tgithub.com/x/a\t0.012s\nFAIL\tgithub.com/x/b\t0.020s", "go test（按包）", 1, 1},
		{"Tests:       1 failed, 9 passed, 10 total", "jest", 9, 1},
		{" Tests  2 failed | 5 passed (7)", "vitest", 5, 2},
		{"# tests 4\n# pass 4\n# fail 0", "node --test", 4, 0},
	}
	for _, c := range cases {
		got := readTests(c.out)
		if got == nil || got.Runner != c.runner || got.Passed != c.passed || got.Failed != c.failed {
			t.Errorf("readTests(%q) = %+v, want %s %d/%d", c.out, got, c.runner, c.passed, c.failed)
		}
	}
	if got := readTests("ok done\nall good"); got != nil {
		t.Errorf("plain output is not a test summary: %+v", got)
	}
}

func TestPipedTestRunIsJudgedByItsSummary(t *testing.T) {
	// `forge test | head` exits 0 even when tests fail; the summary tells.
	failing := commandRecord("m3", 1, call("remote_run", map[string]string{"command": "forge test -vvv 2>&1 | head -50"}),
		`{"exit_code":0,"stdout":"[FAIL] test_k()\nSuite result: FAILED. 2 passed; 1 failed; 0 skipped"}`, false)
	if failing.ok() || failing.proves() {
		t.Fatalf("a failing test run must not pass because head exited 0: %+v", failing)
	}
	silent := commandRecord("m3", 2, call("remote_run", map[string]string{"command": "forge build 2>&1 | tail -5"}), `{"exit_code":0,"stdout":"Compiler run successful"}`, false)
	if !silent.ok() || silent.proves() {
		t.Fatalf("a piped command without a summary is not proof: %+v", silent)
	}
	logged := commandRecord("m1", 3, call("remote_run", map[string]string{"command": loggedForgeRun}),
		`{"exit_code":0,"stdout":"Suite result: ok. 3 passed; 0 failed; 0 skipped\nforge test exit code: 0"}`, false)
	if !logged.proves() {
		t.Fatalf("a real passing run with its summary is proof: %+v", logged)
	}
}
