package orchestrator

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"github.com/minbx/collegent/internal/sandbox"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/tools"
)

type fakeRemote struct {
	mu     sync.Mutex
	comps  []core.RemoteComputer
	grants map[string][]string
	execs  []remote.Where
	pull   []byte              // the next PullNAS archive
	listed []string            // the next PullNAS file list (nil: not listed)
	seeds  map[string][]byte   // computer → the archives SeedNAS got
	used   bool                // SeedNAS finds the directory already in use
	adds   map[string][][]byte // computer → the archives AddNAS got
	files  map[string]string   // the computer's files (path → text), nil: no files
	// natives: ExecIn calls (computer, workspace, nas, command).
	natives [][4]string
	// reaped: Reap calls (computer/run).
	reaped []string
}

func (f *fakeRemote) SeedNAS(_ context.Context, w remote.Where, tgz []byte) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seeds == nil {
		f.seeds = map[string][]byte{}
	}
	f.seeds[w.Computer] = append([]byte(nil), tgz...)
	return !f.used, nil
}

func (f *fakeRemote) Reap(_ context.Context, computer, run string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reaped = append(f.reaped, computer+"/"+run)
	return 0, nil
}

func (f *fakeRemote) AddNAS(_ context.Context, w remote.Where, tgz []byte) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.adds == nil {
		f.adds = map[string][][]byte{}
	}
	f.adds[w.Computer] = append(f.adds[w.Computer], append([]byte(nil), tgz...))
	return true, nil
}

func (f *fakeRemote) PullNAS(context.Context, remote.Where) (remote.NASPull, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := remote.NASPull{Archive: f.pull, Files: f.listed, Listed: f.listed != nil}
	f.pull = nil
	return p, nil
}

func newFakeRemote() *fakeRemote {
	return &fakeRemote{grants: map[string][]string{}, comps: []core.RemoteComputer{
		{ID: "gpu", Name: "GPU 机器", Host: "10.0.0.5", User: "agent", Description: "有 CUDA", Enabled: true, HostFingerprint: "SHA256:x"},
	}}
}

func (f *fakeRemote) Computers() []core.RemoteComputer { return f.comps }
func (f *fakeRemote) Grants() map[string][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string][]string{}
	for k, v := range f.grants {
		out[k] = slices.Clone(v)
	}
	return out
}
func (f *fakeRemote) ForTeam(team string) []core.RemoteComputer {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []core.RemoteComputer
	for _, c := range f.comps {
		if slices.Contains(f.grants[team], c.ID) {
			out = append(out, c)
		}
	}
	return out
}
func (f *fakeRemote) Grant(_ context.Context, team, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants[team] = append(f.grants[team], id)
	return nil
}
func (f *fakeRemote) Revoke(_ context.Context, team, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants[team] = slices.DeleteFunc(f.grants[team], func(x string) bool { return x == id })
	return nil
}
func (f *fakeRemote) Exec(_ context.Context, w remote.Where, _ string) (remote.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs = append(f.execs, w)
	return remote.Result{Stdout: "ok"}, nil
}
func (f *fakeRemote) Read(_ context.Context, _ remote.Where, p string, max int) (remote.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files == nil {
		return remote.File{}, nil
	}
	v, ok := f.files[p]
	if !ok {
		return remote.File{}, fmt.Errorf("%w: no such file: %s", remote.ErrNoSuchFile, p)
	}
	out := remote.File{Path: p, Size: int64(len(v)), Truncated: max > 0 && len(v) > max}
	if out.Truncated {
		v = v[:max]
	}
	out.Text = v
	return out, nil
}
func (f *fakeRemote) Write(_ context.Context, _ remote.Where, p string, data []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files != nil {
		f.files[p] = string(data)
	}
	return p, nil
}
func (f *fakeRemote) ListFiles(context.Context, remote.Where, string) (string, []remote.Entry, error) {
	return "", nil, nil
}

func TestGrantedTeamMembersGetRemoteComputers(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	fr := newFakeRemote()
	team := testTeam(2)
	team.ID = "team-red"
	_ = fr.Grant(context.Background(), "team-red", "gpu")
	r := New(Options{Store: st, Bus: bus, Endpoints: testEndpoints, Tools: sandboxSource{webTools(st)}, Remote: fr})
	done := make(chan bool)
	go func() { done <- waitFinished(t, bus) }()
	time.Sleep(10 * time.Millisecond)
	run, err := r.Start(context.Background(), StartRequest{Prompt: "q", Team: team})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	r.Shutdown(5 * time.Second)
	if run.Tools == nil || len(run.Tools.Remote) != 1 || run.Tools.Remote[0].ID != "gpu" {
		t.Fatalf("snapshot must list the authorized computers: %+v", run.Tools)
	}
	started := map[string]core.AgentStartedPayload{}
	for _, ev := range st.events {
		if ev.Type == core.EvAgentStarted {
			var p core.AgentStartedPayload
			_ = json.Unmarshal(ev.Payload, &p)
			started[p.Agent.ID] = p
		}
	}
	if m := started["member-1"]; !slices.Contains(m.Tools, "remote_run") || !strings.Contains(m.System, "GPU 机器") {
		t.Errorf("members get the remote computer: %v", m.Tools)
	}
	// 11-30: the leader has the same tools there as a member.
	if l := started["leader"]; !slices.Contains(l.Tools, "remote_run") || !slices.Contains(l.Tools, "remote_write_file") {
		t.Errorf("the leader gets the remote computer too: %v", l.Tools)
	}

	// Without a grant: nothing.
	st2, bus2 := newMemStore(), eventbus.New()
	r2 := New(Options{Store: st2, Bus: bus2, Endpoints: testEndpoints, Tools: sandboxSource{webTools(st2)}, Remote: fr})
	other := testTeam(1)
	other.ID = "team-blue"
	go func() { waitFinished(t, bus2) }()
	time.Sleep(10 * time.Millisecond)
	run2, _ := r2.Start(context.Background(), StartRequest{Prompt: "q", Team: other})
	time.Sleep(1500 * time.Millisecond)
	r2.Shutdown(5 * time.Second)
	if len(run2.Tools.Remote) != 0 {
		t.Fatalf("an unauthorized team must not get remote computers: %+v", run2.Tools.Remote)
	}
}

func TestRemoteToolsUseTheRunsDirectories(t *testing.T) {
	fr := newFakeRemote()
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints, Remote: fr})
	rs := &runState{id: "run-7", r: r, remote: fr.comps}
	var run tools.Tool
	for _, x := range r.remoteTools(rs, "member-2") {
		if x.Spec().Name == "remote_run" {
			run = x
		}
	}
	if _, err := run.Call(context.Background(), tools.Env{}, json.RawMessage(`{"command":"nvidia-smi"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := run.Call(context.Background(), tools.Env{}, json.RawMessage(`{"computer":"other","command":"x"}`)); err == nil {
		t.Fatal("a computer the team is not authorized for must be refused")
	}
	if w := fr.execs[0]; w.Computer != "gpu" || w.Run != "run-7" || w.Agent != "member-2" {
		t.Fatalf("where: %+v", w)
	}
}

func TestGrantAlwaysNeedsConfirmation(t *testing.T) {
	cs, m := setupChat(t, *testTeam(1))
	fr := newFakeRemote()
	m.r.remote = fr
	cs.addConv("rg")
	say(t, cs, m, "rg", "你好") // builds the Commander session
	state := m.state("rg")
	var grant, revoke tools.Tool
	for _, x := range m.remoteTools("rg", state) {
		switch x.Spec().Name {
		case "grant_remote_computer":
			grant = x
		case "revoke_remote_computer":
			revoke = x
		}
	}
	result := make(chan string, 1)
	go func() {
		out, err := grant.Call(context.Background(), tools.Env{}, json.RawMessage(`{"team":"红队","computer":"gpu"}`))
		if err != nil {
			out = err.Error()
		}
		result <- out
	}()
	var approval string
	for i := 0; i < 100 && approval == ""; i++ {
		time.Sleep(20 * time.Millisecond)
		for _, ev := range cs.convEvents("rg", core.EvApprovalRequested) {
			var p core.ApprovalRequestedPayload
			_ = json.Unmarshal(ev.Payload, &p)
			if p.Action == "grant_remote_computer" {
				approval = p.ApprovalID
			}
		}
	}
	if approval == "" {
		t.Fatal("granting must ask for confirmation")
	}
	if len(fr.Grants()) != 0 {
		t.Fatal("nothing may be granted before confirmation")
	}
	if err := m.Resolve("rg", approval, true, "", "alice"); err != nil {
		t.Fatal(err)
	}
	if out := <-result; !strings.Contains(out, "已允许") {
		t.Fatalf("grant result: %s", out)
	}
	teams, _ := cs.ListTeams(context.Background(), "")
	if g := fr.Grants()[teams[0].ID]; len(g) != 1 {
		t.Fatalf("grant not recorded: %v", fr.Grants())
	}
	out, err := revoke.Call(context.Background(), tools.Env{}, json.RawMessage(`{"team":"红队","computer":"gpu","requested_by_user":true}`))
	if err != nil || len(fr.Grants()[teams[0].ID]) != 0 {
		t.Fatalf("an explicit revoke runs directly: %v %s", err, out)
	}
}

func TestRemoteTeamDirectoryComesBackToTheNAS(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	fs := &fakeSandbox{files: map[string]string{}}
	r.sandbox = fs
	fr := newFakeRemote()
	r.remote = fr
	rs := &runState{id: "run-sync", r: r, sandboxOn: true, remote: fr.comps}

	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for name, body := range map[string]string{"./report/tests.md": "4 passed", "../escape.txt": "no", "./logs/forge.txt": "Ran 2 tests"} {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = zw.Close()
	fr.pull = buf.Bytes()

	n, warn := r.syncNAS(context.Background(), rs, remote.Where{Computer: "gpu", Run: rs.id, Agent: "member-3"})
	if n != 2 || warn != "" {
		t.Fatalf("synced %d, warning %q", n, warn)
	}
	who := sandbox.Who{Run: rs.id, Agent: "member-5", Access: sandbox.AccessMember}
	if fs.files[key(who, "/nas/report/tests.md")] != "4 passed" || fs.files[key(who, "/nas/logs/forge.txt")] != "Ran 2 tests" {
		t.Fatalf("a teammate without the computer should see the files: %v", fs.files)
	}
	for k := range fs.files {
		if strings.Contains(k, "escape") {
			t.Fatalf("a path outside the team directory was written: %s", k)
		}
	}
	if n, _ := r.syncNAS(context.Background(), rs, remote.Where{Computer: "gpu", Run: rs.id, Agent: "member-3"}); n != 0 {
		t.Fatal("nothing new, nothing written")
	}
}
