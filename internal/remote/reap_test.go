package remote

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The reap script ends this account's processes tagged with the run, and
// leaves the others (another run's, untagged ones) alone.
func TestReapScript(t *testing.T) {
	start := func(tag string) *exec.Cmd {
		c := exec.Command("sleep", "30")
		c.Env = os.Environ()
		if tag != "" {
			c.Env = append(c.Env, "COLLEGENT_RUN="+tag)
		}
		if err := c.Start(); err != nil {
			t.Skip("cannot start sleep:", err)
		}
		return c
	}
	mine, other, plain := start("run-1"), start("run-10"), start("")
	defer other.Process.Kill()
	defer plain.Process.Kill()
	out, err := exec.Command("sh", "-c", "set -- run-1\n"+reapScript).Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(out)) != "1" {
		t.Fatalf("ended %q processes, want 1", out)
	}
	done := make(chan error, 1)
	go func() { done <- mine.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the tagged process still runs")
	}
	for _, c := range []*exec.Cmd{other, plain} {
		st, err := os.ReadFile("/proc/" + strconv.Itoa(c.Process.Pid) + "/stat")
		if err != nil || strings.Contains(string(st), ") Z ") {
			t.Fatal("an untagged or other run's process was ended")
		}
	}
	if RunTag("run-1") != "export COLLEGENT_RUN=run-1\n" || RunTag("bad id;rm") != "" {
		t.Fatal("RunTag")
	}
}
