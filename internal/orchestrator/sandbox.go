package orchestrator

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// SandboxService is what the runner needs from the sandbox service.
type SandboxService interface {
	Status(ctx context.Context) sandbox.Status
	Exec(ctx context.Context, r sandbox.ExecRequest) (sandbox.ExecResult, error)
	Read(ctx context.Context, r sandbox.ReadRequest) (sandbox.ReadResult, error)
	Write(ctx context.Context, r sandbox.WriteRequest) (string, error)
	Delete(ctx context.Context, r sandbox.DeleteRequest) error
	List(ctx context.Context, r sandbox.ListRequest) ([]sandbox.Entry, error)
	Import(ctx context.Context, r sandbox.ImportRequest) (string, error)
	Search(ctx context.Context, r sandbox.SearchRequest) ([]sandbox.SearchHit, error)
	Release(ctx context.Context, run string) error
	CopyNAS(ctx context.Context, from, to string) (int, error)
}

// sandboxReady reports whether a new run's agents get sandboxes, and
// records the container runtime in the run's snapshot.
func (r *Runner) sandboxReady(ctx context.Context, snap *core.ToolSnapshot) bool {
	if r.sandbox == nil || snap == nil || !snap.Settings.SandboxEnabled {
		return false
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st := r.sandbox.Status(sctx)
	if !st.Available {
		r.log.Warn("sandboxes enabled but unavailable; this run has none", "err", st.Error)
		return false
	}
	snap.SandboxRuntime = st.Runtime
	if snap.Settings.SandboxMode == toolcfg.SandboxModeNative {
		if r.native == nil || snap.Settings.NativeComputer == "" || snap.Settings.NativeDataDir == "" {
			r.log.Warn("native sandbox mode without a host computer or data directory; this run has no sandboxes")
			return false
		}
		snap.SandboxRuntime = "native:" + snap.Settings.NativeComputer
	}
	return true
}

func limitsOf(s core.ToolSettings) sandbox.Limits {
	return sandbox.Limits{MemoryMB: s.SandboxMemoryMB, CPUs: s.SandboxCPUs, TimeoutSec: s.SandboxTimeoutSec, DiskMB: s.SandboxDiskMB, MaxContainers: s.SandboxMaxActive}
}

type sbRunInput struct {
	Command string `json:"command" jsonschema:"required" jsonschema_description:"Shell command (sh) run in /workspace, e.g. python3 analyze.py or ls -la /nas"`
}

type sbWriteInput struct {
	Path    string `json:"path" jsonschema:"required,description=File path: relative paths are in /workspace; /nas/... is the team NAS"`
	Content string `json:"content" jsonschema:"required,description=Text content to write (replaces the file)"`
}

type sbReadInput struct {
	Path     string `json:"path" jsonschema:"required"`
	MaxChars int    `json:"max_chars,omitempty" jsonschema:"description=Default 20000"`
}

type sbListInput struct {
	Path string `json:"path,omitempty" jsonschema:"description=Directory to list recursively (default /workspace; /nas for the team NAS)"`
}

type sbDownloadInput struct {
	URL  string `json:"url" jsonschema:"required" jsonschema_description:"Public http(s) URL of a file (PDF, spreadsheet, CSV…)"`
	Path string `json:"path,omitempty" jsonschema:"description=Where to save it (default /workspace/downloads/<file name>; use /nas/... to share with the team)"`
}

type sbImportInput struct {
	Ref string `json:"ref" jsonschema:"required,description=The ref of a file found by kb_search"`
}

// sandboxTools are the tools of an agent's sandbox: a computer for team
// members and single researchers, NAS read access for team leaders.
func (r *Runner) sandboxTools(rs *runState, agentID string, access sandbox.Access) []tools.Tool {
	if !rs.sandboxOn {
		return nil
	}
	who := sandbox.Who{Run: rs.id, Agent: agentID, Access: access}
	lim := limitsOf(rs.kit.Snapshot.Settings)
	native := rs.kit.Snapshot.Settings.SandboxMode == toolcfg.SandboxModeNative
	// fpath: in native mode an agent's /tmp is in its workspace, for the
	// file tools as for its commands.
	fpath := func(p string) string {
		if native && access != sandbox.AccessNASRead {
			return nativeFilePath(p)
		}
		return p
	}
	read := func(ctx context.Context, in sbReadInput) (string, error) {
		in.Path = fpath(in.Path)
		max := in.MaxChars
		if max <= 0 {
			max = 20000
		}
		res, err := r.sandbox.Read(ctx, sandbox.ReadRequest{Who: who, Path: in.Path, MaxBytes: min(max*4, 1<<20)})
		if err != nil {
			return "", err
		}
		// Reading a file is what lets this agent change it later: remember
		// the content it saw, so a write can refuse a file that moved on
		// (readbeforewrite.go).
		r.recordRead(ctx, rs, agentID, "sandbox:"+agentID, res.Path, r.sandboxProbe(who))
		if res.Binary {
			return tools.ToJSON(map[string]any{"path": res.Path, "size": res.Size, "binary": true,
				"note": "binary file; process it with a program (e.g. pdfplumber, pandas) via sandbox_run"}), nil
		}
		text, clipped := tools.Clip(res.Text, max)
		return tools.ToJSON(map[string]any{"path": res.Path, "size": res.Size, "truncated": res.Truncated || clipped, "content": text}), nil
	}
	list := func(ctx context.Context, in sbListInput) (string, error) {
		p := fpath(in.Path)
		if p == "" {
			p = "/workspace"
			if access == sandbox.AccessNASRead {
				p = "/nas"
			}
		}
		es, err := r.sandbox.List(ctx, sandbox.ListRequest{Who: who, Path: p})
		if err != nil {
			return "", err
		}
		var origins map[string]core.FileOrigin
		if _, shared := nasKey(p, false); shared || path.Clean(p) == "/nas" {
			origins = r.origins(ctx, rs.id)
		}
		out := make([]map[string]any, 0, len(es))
		for _, e := range es {
			v := map[string]any{"path": e.Path}
			if e.Dir {
				v["dir"] = true
			} else {
				v["size"] = e.Size
				if o, ok := origins[strings.TrimPrefix(e.Path, "/")]; ok {
					v["made"] = describeOrigin(o, nil)
				}
			}
			out = append(out, v)
		}
		return tools.ToJSON(map[string]any{"path": p, "entries": out}), nil
	}

	if access == sandbox.AccessNASRead {
		return []tools.Tool{
			tools.NewFunc("nas_list", "List the files on your team's shared NAS (/nas). You can read them but not change them or run programs.",
				func(ctx context.Context, _ tools.Env, in sbListInput) (string, error) { return list(ctx, in) }),
			tools.NewFunc("nas_read", "Read a text file from the team NAS, e.g. /nas/results/summary.csv.",
				func(ctx context.Context, _ tools.Env, in sbReadInput) (string, error) { return read(ctx, in) }),
		}
	}

	nasLine := ""
	if access == sandbox.AccessMember {
		nasLine = " The team NAS is mounted at /nas (shared with your teammates; your leader can read it)."
	}
	runDesc := sandboxRunDesc(nasLine)
	if native {
		runDesc = nativeRunDesc(nasLine)
	}
	ts := []tools.Tool{
		tools.NewFunc("sandbox_run",
			runDesc,
			func(ctx context.Context, _ tools.Env, in sbRunInput) (string, error) {
				start := time.Now()
				var res sandbox.ExecResult
				var err error
				if native {
					res, err = r.nativeExec(ctx, rs, who, in.Command)
				} else {
					res, err = r.sandbox.Exec(ctx, sandbox.ExecRequest{Who: who, Limits: lim, Command: in.Command})
				}
				if err != nil {
					return "", err
				}
				if access == sandbox.AccessMember {
					r.recordCommandOutput(ctx, rs, agentID, start, howMade(in.Command))
				}
				stdout, c1 := tools.Clip(res.Stdout, 12000)
				stderr, c2 := tools.Clip(res.Stderr, 4000)
				out := map[string]any{"exit_code": res.ExitCode, "stdout": stdout, "stderr": stderr, "duration_ms": res.DurationMS}
				if res.TimedOut {
					out["timed_out"] = fmt.Sprintf("killed after %d s", lim.TimeoutSec)
				}
				if res.Truncated || c1 || c2 {
					out["truncated"] = true
				}
				if res.Warning != "" {
					out["warning"] = res.Warning
				}
				return tools.ToJSON(out), nil
			}),
		tools.NewFunc("sandbox_write_file", "Write a text file in your sandbox (e.g. a Python script, or a note for the team under /nas). "+
			"Replaces the file, so an existing file must be read with sandbox_read_file first; a file that changed after you read it is refused (read it again).",
			func(ctx context.Context, _ tools.Env, in sbWriteInput) (string, error) {
				in.Path = fpath(in.Path)
				key, shared := nasKey(in.Path, false)
				if shared {
					if err := r.guardCommandOutput(ctx, rs, key); err != nil {
						return "", err
					}
				}
				probe := r.sandboxProbe(who)
				if err := r.readBeforeWrite(ctx, rs, agentID, "sandbox:"+agentID, in.Path, probe); err != nil {
					return "", err
				}
				p, err := r.sandbox.Write(ctx, sandbox.WriteRequest{Who: who, Limits: lim, Path: in.Path, Data: []byte(in.Content)})
				if err != nil {
					return "", err
				}
				r.recordWritten(ctx, rs, agentID, "sandbox:"+agentID, p, probe)
				if shared {
					r.setOrigin(rs, key, agentID, madeByHand, "")
				}
				return "已写入 " + p, nil
			}),
		tools.NewFunc("sandbox_read_file", "Read a text file from your sandbox (/workspace or /nas).",
			func(ctx context.Context, _ tools.Env, in sbReadInput) (string, error) { return read(ctx, in) }),
		tools.NewFunc("sandbox_list_files", "List files in your sandbox.",
			func(ctx context.Context, _ tools.Env, in sbListInput) (string, error) { return list(ctx, in) }),
	}
	if rs.kit.Downloader != nil {
		dl := tools.NewFunc("sandbox_download",
			"Download a file (PDF, spreadsheet, CSV, data file, wordlist…) from a public URL into your sandbox, of any size. "+
				"checks it against the domain rules and records it as a source: cite it with the returned source_id. Counts toward the web call budget. "+
				"Downloading over a file only replaces it if you read that file first.",
			func(ctx context.Context, env tools.Env, in sbDownloadInput) (string, error) {
				p := fpath(strings.TrimSpace(in.Path))
				named := p != "" && !strings.HasSuffix(p, "/")
				probe := r.sandboxProbe(who)
				if named {
					// Refuse an overwrite before spending a download on it.
					if err := r.readBeforeWrite(ctx, rs, agentID, "sandbox:"+agentID, p, probe); err != nil {
						return "", err
					}
				}
				if native {
					// The host downloads it itself: no size limit.
					if !named {
						if p == "" {
							p = "/workspace/downloads/"
						}
						p += tools.DownloadName(in.URL)
						if err := r.readBeforeWrite(ctx, rs, agentID, "sandbox:"+agentID, p, probe); err != nil {
							return "", err
						}
					}
					dest := p
					if !strings.HasPrefix(dest, "/") {
						dest = "/workspace/" + dest
					}
					got, id, err := tools.StreamDownload(ctx, rs.kit.Downloader, env, in.URL, dest,
						func(cmd string) (tools.ShellResult, error) {
							return shellResult(r.nativeRun(ctx, rs, who, cmd, tools.StreamTimeoutSec))
						},
						func(max int) (string, bool) {
							res, err := r.sandbox.Read(ctx, sandbox.ReadRequest{Who: who, Path: dest, MaxBytes: max})
							if err != nil || res.Binary {
								return "", false
							}
							return res.Text, true
						})
					if err != nil {
						return "", err
					}
					r.recordWritten(ctx, rs, agentID, "sandbox:"+agentID, dest, probe)
					return tools.ToJSON(map[string]any{"path": dest, "source_id": id, "url": got.FinalURL, "content_type": got.ContentType, "size": got.Size}), nil
				}
				d, err := rs.kit.Downloader.Download(ctx, env, in.URL)
				if err != nil {
					return "", err
				}
				if !named {
					name := path.Base(d.Filename)
					if name == "" || name == "." || name == "/" {
						name = "download"
					}
					if p == "" {
						p = "/workspace/downloads/"
					}
					p += name
					if err := r.readBeforeWrite(ctx, rs, agentID, "sandbox:"+agentID, p, probe); err != nil {
						return "", err
					}
				}
				saved, err := r.sandbox.Write(ctx, sandbox.WriteRequest{Who: who, Limits: lim, Path: p, Data: d.Data})
				if err != nil {
					return "", err
				}
				r.recordWritten(ctx, rs, agentID, "sandbox:"+agentID, saved, probe)
				return tools.ToJSON(map[string]any{"path": saved, "source_id": d.SourceID, "url": d.URL, "content_type": d.ContentType, "size": len(d.Data)}), nil
			})
		ts = append(ts, tools.WithBudget(rs.kit.Budget, dl)...)
	}
	if rs.mission.UseKB {
		ts = append(ts, tools.NewFunc("sandbox_import",
			"Copy a team NAS file found by kb_search (from an earlier, finished mission) into /workspace/kb/.",
			func(ctx context.Context, _ tools.Env, in sbImportInput) (string, error) {
				run, p, ok := strings.Cut(strings.TrimSpace(in.Ref), ":")
				if !ok {
					return "", errors.New("ref must look like <run_id>:/nas/<path>, as returned by kb_search")
				}
				archived, err := r.store.ListArchivedTeamRuns(ctx, rs.mission.ProjectID)
				if err != nil {
					return "", err
				}
				if !containsRun(archived, run) {
					return "", errors.New("that file is not in the knowledge base (its mission is not finished)")
				}
				// Import writes <workspace>/kb/<base name> (sandbox.Manager.Import):
				// gate that path like any other write.
				rel := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(strings.TrimPrefix(p, "/"), "nas")), "/")
				dst := "/workspace/kb/" + path.Base(rel)
				probe := r.sandboxProbe(who)
				if err := r.readBeforeWrite(ctx, rs, agentID, "sandbox:"+agentID, dst, probe); err != nil {
					return "", err
				}
				saved, err := r.sandbox.Import(ctx, sandbox.ImportRequest{Who: who, Limits: lim, FromRun: run, Path: p})
				if err != nil {
					return "", err
				}
				r.recordWritten(ctx, rs, agentID, "sandbox:"+agentID, saved, probe)
				return "已复制到 " + saved, nil
			}))
	}
	return ts
}

// sandboxRunDesc describes sandbox_run: the container image's sh and what is
// installed in it.
// nativeRunDesc describes sandbox_run in native mode: the host itself.
func nativeRunDesc(nasLine string) string {
	return "Run a shell command on the host machine itself, under your team's account: no sandbox and no isolation, with every command " +
		"installed there and its network. It starts in your workspace directory ($WORKSPACE, which the file tools call /workspace); " +
		"the team directory is $NAS (also ./nas; the file tools call it /nas), and /workspace/… and /nas/… work in commands and in scripts as they do in the file tools. " +
		"/tmp is yours too (tmp/ in your workspace, the file tools see it as /tmp as well); do not use the machine's other temporary directories. " +
		"Other users' files and the platform itself are on this machine too: leave them alone." + nasLine
}

func sandboxRunDesc(nasLine string) string {
	return "Run a shell command on your own computer: an isolated Linux sandbox with Python 3 (pandas, numpy, scipy, matplotlib, " +
		"pdfplumber, pypdf, openpyxl, python-docx, beautifulsoup4, pillow, playwright), Node.js, headless Chromium, jq, ripgrep, sqlite3 and poppler-utils. " +
		"To run a web page or game you built, use `webshot PAGE OUT.png [--size WxH] [--do STEP]...` (see `webshot --help`): it opens the page in Chromium, " +
		"clicks, holds, presses keys, takes screenshots and prints the page's errors. " +
		"It has NO network: get files with sandbox_download. Your files are in /workspace." + nasLine
}

func containsRun(runs []core.ArchivedRun, id string) bool {
	for _, r := range runs {
		if r.RunID == id {
			return true
		}
	}
	return false
}

// kbFiles searches the team NAS files of finished missions.
func (r *Runner) kbFiles(ctx context.Context, project, q string, limit int, reveal bool) ([]map[string]any, error) {
	if r.sandbox == nil {
		return nil, nil
	}
	runs, err := r.store.ListArchivedTeamRuns(ctx, project)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	by := map[string]core.ArchivedRun{}
	ids := make([]string, 0, len(runs))
	for _, a := range runs {
		by[a.RunID] = a
		ids = append(ids, a.RunID)
	}
	hits, err := r.sandbox.Search(ctx, sandbox.SearchRequest{Runs: ids, Query: q, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(hits))
	for _, h := range hits {
		a := by[h.Run]
		v := map[string]any{"ref": h.Run + ":" + h.Path, "path": h.Path, "mission": a.MissionTitle}
		if reveal {
			v["team"] = a.TeamName
		}
		if h.Excerpt != "" {
			v["excerpt"] = h.Excerpt
		}
		out = append(out, v)
	}
	return out, nil
}

type viewImageInput struct {
	Path  string `json:"path" jsonschema:"required" jsonschema_description:"A PNG, JPEG, GIF or WebP file, e.g. /nas/shots/start.png or shot.png in /workspace"`
	Frame int    `json:"frame,omitempty" jsonschema_description:"For an animated GIF: which frame to show, from 1 (default 1). The result says how many frames it has."`
}

// maxImageBytes caps one picture shown to a model.
const maxImageBytes = 4 << 20

// imageTools let an agent whose model sees images look at pictures on its
// computer or the team NAS: screenshots of the pages it built, charts.
func (r *Runner) imageTools(rs *runState, s seat, access sandbox.Access) []tools.Tool {
	if !rs.sandboxOn || !s.model.Vision {
		return nil
	}
	who := sandbox.Who{Run: rs.id, Agent: s.info.ID, Access: access}
	where := "on your computer (/workspace) or the team NAS (/nas)"
	switch access {
	case sandbox.AccessNASRead:
		where = "on the team NAS (/nas), e.g. screenshots your members saved there"
	case sandbox.AccessSolo:
		where = "on your computer (/workspace)"
	}
	return []tools.Tool{tools.NewFunc("view_image",
		"Look at a picture "+where+": a screenshot (see webshot), a chart, a photo. The picture is shown to you with the result.",
		func(ctx context.Context, _ tools.Env, in viewImageInput) (string, error) {
			if rs.kit.Snapshot != nil && rs.kit.Snapshot.Settings.SandboxMode == toolcfg.SandboxModeNative && access != sandbox.AccessNASRead {
				in.Path = nativeFilePath(in.Path)
			}
			res, err := r.sandbox.Read(ctx, sandbox.ReadRequest{Who: who, Path: in.Path, MaxBytes: maxImageBytes, Raw: true})
			if err != nil {
				return "", err
			}
			mt := http.DetectContentType(res.Data)
			switch mt {
			case "image/png", "image/jpeg", "image/gif", "image/webp":
			default:
				return "", fmt.Errorf("%s is not a PNG, JPEG, GIF or WebP picture (%s)", res.Path, mt)
			}
			cfg, _, err := image.DecodeConfig(bytes.NewReader(res.Data))
			size := ""
			if err == nil {
				if cfg.Width > 8000 || cfg.Height > 8000 {
					return "", fmt.Errorf("%s is %d×%d; make it smaller than 8000×8000", res.Path, cfg.Width, cfg.Height)
				}
				size = fmt.Sprintf("%d×%d, ", cfg.Width, cfg.Height)
			}
			// Decode the whole picture before the model sees it (Go has no WebP
			// decoder; those go as they are). A damaged one — a CTF picture with
			// a wrong checksum, a cut-off download — makes the model's API refuse
			// the request, and once it is in the conversation every later turn is
			// refused too: run 01a24e50…73b5 died on a PNG with a bad IHDR CRC,
			// and again when it was resumed.
			if mt != "image/webp" {
				if _, _, err := image.Decode(bytes.NewReader(res.Data)); err != nil {
					return "", fmt.Errorf("%s cannot be decoded as a picture (%v), so it is not shown: it may be damaged, perhaps on purpose. Repair or convert it first (pngcheck, Python, ImageMagick), then look at the result", res.Path, err)
				}
			}
			data, note := res.Data, ""
			if mt == "image/gif" {
				still, frames, ok, err := gifFrame(res.Data, in.Frame)
				if err != nil {
					return "", fmt.Errorf("%s: %v", res.Path, err)
				}
				if ok {
					n := max(in.Frame, 1)
					data, mt = still, "image/png"
					note = fmt.Sprintf(" It is an animated GIF of %d frames; this is frame %d as a still picture (frame: n shows another; to compare many, extract them with Python PIL or ImageMagick).", frames, n)
				}
			}
			if !tools.ShowImage(ctx, provider.Image{MediaType: mt, Data: data}) {
				return "", errors.New("pictures cannot be shown here")
			}
			tools.Annotate(ctx, "image", res.Path)
			return fmt.Sprintf("Showing %s (%s%s).%s", res.Path, size, sizeText(res.Size), note), nil
		})}
}

// recordCommandOutput marks the shared files a command on the agent's own
// computer created or changed with how the command made them.
func (r *Runner) recordCommandOutput(ctx context.Context, rs *runState, agentID string, since time.Time, how string) {
	if r.files == nil {
		return
	}
	if _, ok := r.store.(originStore); !ok {
		return
	}
	es, err := r.files.Tree(ctx, rs.id)
	if err != nil {
		return
	}
	known := r.origins(ctx, rs.id)
	for _, e := range es {
		if e.Dir || !strings.HasPrefix(e.Path, "nas/") || e.Modified.Before(since) {
			continue
		}
		if commandDidNotWrite(known[e.Path], agentID, since, e.Modified) {
			continue
		}
		r.setOrigin(rs, e.Path, agentID, how, "")
	}
}

// commandDidNotWrite: a file changed while a command ran, but someone else
// recorded writing it during that time and it has not changed since — a
// teammate wrote it (with a file tool or a command of their own) while
// this command was running. Run 01a1d4f2…b8e60e9: a reviewer's 22-second
// screenshot command took over the implementation the coder wrote by hand
// in the middle of it.
func commandDidNotWrite(o core.FileOrigin, agentID string, since, modified time.Time) bool {
	return o.Agent != "" && o.Agent != agentID && !o.At.Before(since) && !modified.After(o.At)
}

// nativeExec runs an agent's command on the host (native sandbox mode), in
// the host's view of its sandbox directories. The sandbox service creates
// them first (with the owner the host account shares), so the file tools and
// the commands see the same files.
func (r *Runner) nativeExec(ctx context.Context, rs *runState, who sandbox.Who, command string) (sandbox.ExecResult, error) {
	res, err := r.nativeRun(ctx, rs, who, command, rs.kit.Snapshot.Settings.SandboxTimeoutSec)
	if err != nil {
		return sandbox.ExecResult{}, err
	}
	out := sandbox.ExecResult{ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr, TimedOut: res.TimedOut, Truncated: res.Truncated, DurationMS: res.DurationMS}
	if len(res.Warnings) > 0 {
		out.Warning = strings.Join(res.Warnings, " ")
	}
	return out, nil
}

// nativeRun runs a command on the host in the agent's directories, with the
// given time limit (seconds).
// NativeHost runs native-mode sandboxes on a remote computer (the
// remote computers' manager).
type NativeHost interface {
	// ExecIn runs a command in given directories. fallback is the command
	// for a machine where it cannot get its own /workspace, /nas and /tmp:
	// with those paths rewritten. timeoutSec > 0 replaces the computer's
	// time limit.
	ExecIn(ctx context.Context, computer, workspace, nas, command, fallback string, timeoutSec int) (remote.Result, error)
	// Reap ends the processes a finished run left on a computer.
	Reap(ctx context.Context, computer, run string) (int, error)
}

// shellResult is a remote computer's result as a tool sees it.
func shellResult(res remote.Result, err error) (tools.ShellResult, error) {
	return tools.ShellResult{Stdout: res.Stdout, Stderr: res.Stderr, ExitCode: res.ExitCode, TimedOut: res.TimedOut}, err
}

func (r *Runner) nativeRun(ctx context.Context, rs *runState, who sandbox.Who, command string, timeoutSec int) (remote.Result, error) {
	set := rs.kit.Snapshot.Settings
	if r.native == nil {
		return remote.Result{}, errors.New("native mode: remote computers are not available")
	}
	if _, err := r.sandbox.List(ctx, sandbox.ListRequest{Who: who, Path: "/workspace"}); err != nil {
		return remote.Result{}, fmt.Errorf("prepare the workspace: %w", err)
	}
	ws, nas := nativeDirs(set.NativeDataDir, who)
	if who.Access == sandbox.AccessSolo {
		// A single agent has no team directory, and the run directory is not
		// the host account's to create one in: keep it inside the workspace.
		nas = path.Join(ws, "nas")
	}
	tag := remote.RunTag(rs.id) // so what it leaves running can be ended with the run
	return r.native.ExecIn(ctx, set.NativeComputer, ws, nas, tag+command, tag+nativeCommand(command, ws, nas), timeoutSec)
}

// nativeDirs: the host's paths of an agent's workspace and its team's NAS,
// laid out as the sandbox service keeps them (runs/<run>/agents/<agent>,
// runs/<run>/nas).
func nativeDirs(dataDir string, who sandbox.Who) (workspace, nas string) {
	run := path.Join(dataDir, "runs", who.Run)
	return path.Join(run, "agents", who.Agent), path.Join(run, "nas")
}

// nativePath finds /workspace and /nas in a command; nativeCommand maps the
// ones where a path starts (at the start, after a space, quote, =, :, ( or >)
// and that end there or continue with /, so the paths agents are told about
// reach the host's directories. The neighbours are checked by hand: a regexp
// that consumed them would miss the second of two adjacent paths.
// /tmp goes to tmp/ in the workspace (nativeTmp): the host's /tmp is a
// memory disk shared with everything else on the machine, and the file tools
// cannot see it (run 01a25085…adba: view_image of /tmp/spec89.png failed).
var nativePath = regexp.MustCompile(`/(workspace|nas|tmp)`)

// nativeTmp is where an agent's /tmp is, inside its workspace.
const nativeTmp = "tmp"

// nativeFilePath gives the file tools' path for a path an agent uses in
// native mode: /tmp/… is in its workspace, like in its commands.
func nativeFilePath(p string) string {
	c := path.Clean(strings.TrimSpace(p))
	if c == "/tmp" || strings.HasPrefix(c, "/tmp/") {
		return "/workspace/" + nativeTmp + strings.TrimPrefix(c, "/tmp")
	}
	return p
}

func nativeCommand(command, workspace, nas string) string {
	var b strings.Builder
	last := 0
	for _, m := range nativePath.FindAllStringSubmatchIndex(command, -1) {
		i, j := m[0], m[1]
		if i > 0 && !strings.ContainsRune(" \t\n'\"=:(>", rune(command[i-1])) {
			continue
		}
		if j < len(command) && !strings.ContainsRune("/ \t\n'\");:|&", rune(command[j])) {
			continue
		}
		dir := workspace
		switch command[m[2]:m[3]] {
		case "nas":
			dir = nas
		case "tmp":
			dir = path.Join(workspace, nativeTmp)
		}
		b.WriteString(command[last:i])
		b.WriteString(dir)
		last = j
	}
	b.WriteString(command[last:])
	return b.String()
}
