package orchestrator

import (
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
)

func TestCommandDidNotWrite(t *testing.T) {
	start := time.Date(2026, 11, 13, 13, 15, 44, 0, time.UTC)
	handWrite := core.FileOrigin{Agent: "member-2", How: madeByHand, At: start.Add(8 * time.Second)}
	cases := []struct {
		name     string
		o        core.FileOrigin
		modified time.Time
		want     bool
	}{
		// run 01a1d4f2…: the coder wrote index.html by hand while the
		// reviewer's screenshot command ran; the file did not change after.
		{"teammate wrote it meanwhile", handWrite, start.Add(8 * time.Second), true},
		{"changed again after the teammate", handWrite, start.Add(15 * time.Second), false},
		{"teammate wrote it before the command", core.FileOrigin{Agent: "member-2", At: start.Add(-time.Minute)}, start.Add(5 * time.Second), false},
		{"own earlier write", core.FileOrigin{Agent: "member-3", At: start.Add(2 * time.Second)}, start.Add(2 * time.Second), false},
		{"no origin yet", core.FileOrigin{}, start.Add(time.Second), false},
	}
	for _, c := range cases {
		if got := commandDidNotWrite(c.o, "member-3", start, c.modified); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestAuditNamesOtherTeams(t *testing.T) {
	ar := &auditRun{target: core.Run{ID: "run-a", Team: &core.TeamConfig{Leader: core.AgentConfig{Name: "队长-Latest"},
		Members: []core.AgentConfig{{Name: "调研"}, {Name: "编码"}, {Name: "测试-Fast"}}}}}
	if got := ar.party("leader", "run-b", "跳一跳复刻B队·队长-Large4", "B3"); got != "跳一跳复刻B队·队长-Large4（外队，代号 B3）" {
		t.Fatalf("other team's leader named %q", got)
	}
	if got := ar.party("member-3", "run-a", "跳一跳复刻A队·测试-Fast", "P5"); got != "测试-Fast" {
		t.Fatalf("own member named %q", got)
	}
	if got := ar.party("leader", "", "", ""); got != "队长-Latest" {
		t.Fatalf("own leader named %q", got)
	}
}
