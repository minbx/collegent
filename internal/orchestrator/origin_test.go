package orchestrator

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

func (m *memStore) SetNASFileOrigin(_ context.Context, runID string, o core.FileOrigin) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.origins == nil {
		m.origins = map[string]map[string]core.FileOrigin{}
	}
	if m.origins[runID] == nil {
		m.origins[runID] = map[string]core.FileOrigin{}
	}
	m.origins[runID][o.Path] = o
	return nil
}

func (m *memStore) ListNASFileOrigins(_ context.Context, runID string) (map[string]core.FileOrigin, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]core.FileOrigin{}
	for k, v := range m.origins[runID] {
		out[k] = v
	}
	return out, nil
}

func tgz(files map[string]string) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}

// A test log a member produced on a remote computer cannot be replaced by a
// teammate writing a file of the same name by hand.
func TestHandWrittenFileCannotReplaceCommandOutput(t *testing.T) {
	st := newMemStore()
	r := newTestRunner(st, eventbus.New())
	fs := &fakeSandbox{files: map[string]string{}}
	r.sandbox = fs
	fr := newFakeRemote()
	withRemote(r, fr)
	rs := &runState{id: "run-o", r: r, sandboxOn: true,
		kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{}, Downloader: &tools.Downloader{}, Budget: tools.NewBudget(0)}}
	ctx := context.Background()

	// member-3 runs the tests on the remote computer; the log comes back.
	fr.pull = tgz(map[string]string{"./tests/logs/real.log": "Ran 2 tests\n[PASS] test_a() (gas: 8975763)"})
	out, err := toolNamed(t, remoteToolsOf(r, rs, fr, "member-3"), "remote_run").Call(ctx, tools.Env{}, json.RawMessage(`{"command":"forge test > tests/logs/real.log"}`))
	if err != nil || !strings.Contains(out, `"nas_synced": 1`) {
		t.Fatalf("sync: %s %v", out, err)
	}
	if o := st.origins[rs.id]["nas/tests/logs/real.log"]; o.How != madeByCommand || o.Agent != "member-3" || o.Computer != "gpu" {
		t.Fatalf("origin of the synced log: %+v", o)
	}

	call := func(agent, name string, in any) (string, error) {
		for _, tl := range r.sandboxTools(rs, agent, sandbox.AccessMember) {
			if tl.Spec().Name == name {
				b, _ := json.Marshal(in)
				return tl.Call(ctx, tools.Env{RunID: rs.id, AgentID: agent}, b)
			}
		}
		t.Fatalf("no tool %s", name)
		return "", nil
	}
	// member-5 tries to write its own version of the log.
	_, err = call("member-5", "sandbox_write_file", map[string]string{"path": "/nas/tests/logs/real.log", "content": "[PASS] (gas: 123456)"})
	if err == nil || !strings.Contains(err.Error(), "运行命令产生") {
		t.Fatalf("a hand-written file must not replace command output: %v", err)
	}
	who := sandbox.Who{Run: rs.id, Agent: "member-5", Access: sandbox.AccessMember}
	if got := fs.files[key(who, "/nas/tests/logs/real.log")]; !strings.Contains(got, "8975763") {
		t.Fatalf("the real log was changed: %q", got)
	}
	// Writing an analysis under another name is fine, and recorded as hand-written.
	if _, err := call("member-5", "sandbox_write_file", map[string]string{"path": "/nas/report/analysis.md", "content": "见 real.log"}); err != nil {
		t.Fatal(err)
	}
	if o := st.origins[rs.id]["nas/report/analysis.md"]; o.How != madeByHand || o.Agent != "member-5" {
		t.Fatalf("origin of the analysis: %+v", o)
	}
	// Files in the agent's own workspace are not the team's and not tracked.
	if _, err := call("member-5", "sandbox_write_file", map[string]string{"path": "nas/tests/logs/real.log", "content": "draft"}); err != nil {
		t.Fatalf("a relative path is in the agent's workspace: %v", err)
	}
	if describeOrigin(st.origins[rs.id]["nas/tests/logs/real.log"], map[string]string{"member-3": "测试复现"}) != "测试复现在远程电脑 gpu 上运行命令产生的" {
		t.Fatal("description")
	}
}
