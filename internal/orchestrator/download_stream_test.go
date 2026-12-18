package orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/tools"
)

// recSources keeps the last source recorded.
type recSources struct{ content string }

func (s *recSources) InsertSource(_ context.Context, _, _, url, _, _, content string) (core.Source, error) {
	s.content = content
	return core.Source{ID: "src-1", URL: url}, nil
}

func TestStreamDownloadFollowsTheDomainRules(t *testing.T) {
	d := &tools.Downloader{Store: &recSources{}, Policy: tools.DomainPolicy{Blocked: []string{"writeups.example"}}}
	var cmds []string
	run := func(cmd string) (remote.Result, error) {
		cmds = append(cmds, cmd)
		return remote.Result{Stdout: "https://writeups.example/flag.txt\ntext/plain\n10\n"}, nil
	}
	if _, _, err := streamDownload(context.Background(), d, tools.Env{}, "https://writeups.example/a", "/workspace/a", run, nil); err == nil || len(cmds) != 0 {
		t.Fatalf("a blocked site is not downloaded: %v %v", err, cmds)
	}
	if _, _, err := streamDownload(context.Background(), d, tools.Env{}, "https://short.example/x", "/workspace/x", run, nil); err == nil || len(cmds) != 2 || !strings.HasPrefix(cmds[1], "rm -f") {
		t.Fatalf("redirected to a blocked site: removed: %v %v", err, cmds)
	}
}

func TestDownloadName(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/a/b/releases/download/data/rockyou.txt": "rockyou.txt",
		"https://example.com/":                "download",
		"https://example.com/x%20y.zip?raw=1": "x y.zip",
		"https://example.com/..":              "download",
	} {
		if got := downloadName(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

// Run 01a250a5…ad4e: rockyou.txt was refused at 25 MB. A download on the
// agent's computer has no size limit, still follows the domain rules, and
// keeps a big file's content out of the source record.
func TestStreamDownload(t *testing.T) {
	st := &recSources{}
	d := &tools.Downloader{Store: st}
	var cmds []string
	run := func(cmd string) (remote.Result, error) {
		cmds = append(cmds, cmd)
		return remote.Result{Stdout: "https://github.com/x/rockyou.txt\ntext/plain; charset=utf-8\n139921497\n"}, nil
	}
	got, id, err := streamDownload(context.Background(), d, tools.Env{RunID: "run-1"}, "https://github.com/x/rockyou.txt", "/workspace/downloads/rockyou.txt", run,
		func(int) (string, bool) { t.Fatal("a 133 MB file is not read back"); return "", false })
	if err != nil {
		t.Fatal(err)
	}
	if got.size != 139921497 || got.contentType != "text/plain" || id == "" {
		t.Fatalf("%+v %q", got, id)
	}
	if !strings.Contains(cmds[0], "'/workspace/downloads/rockyou.txt'") || !strings.Contains(cmds[0], "curl -sSL --fail") {
		t.Fatalf("command: %s", cmds[0])
	}
	if !strings.Contains(st.content, "136642 KB") {
		t.Fatalf("source content: %q", st.content)
	}
	if _, err := parseCurl(remote.Result{ExitCode: 22, Stderr: "curl: (22) The requested URL returned error: 404"}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("a failed download: %v", err)
	}
}
