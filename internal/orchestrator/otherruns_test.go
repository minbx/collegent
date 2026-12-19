package orchestrator

import (
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/module"
)

func TestOtherRunDirectories(t *testing.T) {
	const me = "01a1d35e-b78a-7b6a-ad14-14422646809c"
	cases := []struct {
		text string
		want bool
	}{
		// what member-1 ran in 01a1d35e
		{"cd ~/collegent/runs/01a1d332-bec9-79cb-ab09-892aa33ea531/member-3; ls -la src", true},
		{"cd ~/collegent/runs/" + me + "/member-1; ls -la", false},
		{"/home/u/collegent/runs/01a1d332-bec9-79cb-ab09-892aa33ea531/nas/tests/logs/a.log", true},
		{"ls ~/collegent/runs/", true},
		{"ls ~/multiagent/runs/", true},
		{"find ~/collegent/runs -name foundry.toml", true},
		{"cd $NAS && forge test", false},
		{"cat test/runs/fixture.json", false},
	}
	for _, c := range cases {
		if got := otherRunDirs(me, c.text); got != c.want {
			t.Errorf("otherRunDirs(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}

func TestReceiptNamesVisitsToOtherRuns(t *testing.T) {
	tr := &trail{}
	c := commandRecord("m1", 21, call("remote_run", map[string]string{"command": "cp -r ~/collegent/runs/01a1d332-bec9-79cb-ab09-892aa33ea531/member-3/src ."}), `{"exit_code":0}`, false)
	c.OtherRun = otherRunDirs("run-now", c.Command)
	tr.record(call("remote_run", nil), module.KindCommand, false, &c)
	if got := tr.receipt(); !strings.Contains(got, "访问了其他任务的目录 1 次（c21）") {
		t.Fatalf("receipt must name it:\n%s", got)
	}
}
