package orchestrator

import (
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
)

// Run 01a250a5…ad4e: what a flag submission returned was not in the receipt,
// so members pasted it into their reports. Plugin calls that change
// something now are, with their results; read-only ones are left out.
func TestReceiptHasPluginCalls(t *testing.T) {
	rs := &runState{plugins: []core.Plugin{{ID: "ctfd", Tools: []core.PluginTool{
		{Name: "ctf_challenge", ReadOnly: true}, {Name: "ctf_submit_flag"},
	}}}}
	if _, ok := rs.pluginTool("ctfd__ctf_challenge"); !ok {
		t.Fatal("lookup")
	}
	if _, ok := rs.pluginTool("sandbox_run"); ok {
		t.Fatal("not a plugin tool")
	}
	tr := &trail{}
	for _, c := range []struct{ name, in, out string }{
		{"ctfd__ctf_challenge", `{"id":29}`, `{"name":"Sounds Nice"}`},
		{"ctfd__ctf_submit_flag", `{"id":29,"flag":"DUCTF{x}"}`, "{\n \"status\": \"correct\"\n}"},
	} {
		if pt, ok := rs.pluginTool(c.name); ok && !pt.ReadOnly {
			tr.recordPlugin(c.name, []byte(c.in), c.out, false)
		}
	}
	got := tr.receipt()
	if !strings.Contains(got, "插件调用（会改变状态的）1 次") ||
		!strings.Contains(got, `ctfd__ctf_submit_flag {"id":29,"flag":"DUCTF{x}"} → { "status": "correct" }`) ||
		strings.Contains(got, "ctf_challenge") {
		t.Fatalf("receipt:\n%s", got)
	}
}
