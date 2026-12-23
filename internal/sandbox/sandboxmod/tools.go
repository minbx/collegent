package sandboxmod

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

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

// Tools are the tools of an agent's computer, and for leaders and the
// Commander those for the project's other teams (project.go).
func (m *Module) Tools(_ context.Context, s module.Seat) []tools.Tool {
	access, ok := accessOf(s.Role)
	if !ok || !s.Run.Sandbox() {
		if s.Role == prompts.Commander {
			return m.projectTools(s) // looking needs no computer of its own
		}
		return nil
	}
	agentID := s.AgentID
	set := settingsOf(s.Run)
	who := sandbox.Who{Run: s.Run.ID(), Agent: agentID, Access: access, Project: s.Run.ProjectID()}
	lim := limitsOf(set)
	native := set.SandboxMode == toolcfg.SandboxModeNative
	// fpath: in native mode an agent's /tmp is in its workspace, for the
	// file tools as for its commands.
	fpath := func(p string) string {
		if native {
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
		res, err := m.sv.Read(ctx, sandbox.ReadRequest{Who: who, Path: in.Path, MaxBytes: min(max*4, 1<<20)})
		if err != nil {
			return "", err
		}
		// Reading a file is what lets this agent change it later: remember
		// the content it saw, so a write can refuse a file that moved on
		// (readbeforewrite.go).
		s.Files.Read(ctx, "sandbox:"+agentID, res.Path, m.probe(who))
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
		}
		es, err := m.sv.List(ctx, sandbox.ListRequest{Who: who, Path: p})
		if err != nil {
			return "", err
		}
		var origins map[string]core.FileOrigin
		if _, shared := s.Files.NASKey(p, false); shared || path.Clean(p) == "/nas" {
			origins = s.Files.Origins(ctx)
		}
		out := make([]map[string]any, 0, len(es))
		for _, e := range es {
			v := map[string]any{"path": e.Path}
			if e.Dir {
				v["dir"] = true
			} else {
				v["size"] = e.Size
				if o, ok := origins[strings.TrimPrefix(e.Path, "/")]; ok {
					v["made"] = module.DescribeOrigin(o, nil)
				}
			}
			out = append(out, v)
		}
		return tools.ToJSON(map[string]any{"path": p, "entries": out}), nil
	}

	nasLine := ""
	if access == sandbox.AccessMember {
		nasLine = " The team NAS is mounted at /nas (shared with your teammates; your leader can read it)."
		if s.Role == prompts.Leader {
			nasLine = " The team NAS is mounted at /nas (shared with your members). Use this computer to check your members' work; the work itself is theirs."
		}
	}
	if s.Role == prompts.Commander {
		nasLine = " This is your computer for looking into things: reproduce a problem, read code, check data and results. " +
			"Changes and deliverables are the teams' work: hand them on with what you found. Programs left running end with your reply; files stay."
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
				if s.Role == prompts.Commander {
					s.Run.SetValue(usedKey{}, true)
				}
				var res sandbox.ExecResult
				var err error
				if native {
					res, err = m.nativeExec(ctx, set, s.Run.ProjectID(), who, in.Command)
				} else {
					res, err = m.sv.Exec(ctx, sandbox.ExecRequest{Who: who, Limits: lim, Command: in.Command})
				}
				if err != nil {
					return "", err
				}
				if access == sandbox.AccessMember {
					s.Files.CommandRan(ctx, start, s.Files.HowMade(in.Command))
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
				if hint := m.missingHint(ctx, s.Run.ProjectID(), native, res.Stdout+"\n"+res.Stderr); hint != "" {
					out["hint"] = hint
				}
				return tools.ToJSON(out), nil
			}),
		tools.NewFunc("sandbox_write_file", "Write a text file in your sandbox (e.g. a Python script, or a note for the team under /nas). "+
			"Replaces the file, so an existing file must be read with sandbox_read_file first; a file that changed after you read it is refused (read it again).",
			func(ctx context.Context, _ tools.Env, in sbWriteInput) (string, error) {
				in.Path = fpath(in.Path)
				key, shared := s.Files.NASKey(in.Path, false)
				if shared {
					if err := s.Files.GuardHandWrite(ctx, key); err != nil {
						return "", err
					}
				}
				probe := m.probe(who)
				if err := s.Files.BeforeWrite(ctx, "sandbox:"+agentID, in.Path, probe); err != nil {
					return "", err
				}
				p, err := m.sv.Write(ctx, sandbox.WriteRequest{Who: who, Limits: lim, Path: in.Path, Data: []byte(in.Content)})
				if err != nil {
					return "", err
				}
				s.Files.Written(ctx, "sandbox:"+agentID, p, probe)
				if shared {
					s.Files.SetOrigin(key, module.MadeByHand, "")
				}
				return "已写入 " + p, nil
			}),
		tools.NewFunc("sandbox_read_file", "Read a text file from your sandbox (/workspace or /nas).",
			func(ctx context.Context, _ tools.Env, in sbReadInput) (string, error) { return read(ctx, in) }),
		tools.NewFunc("sandbox_list_files", "List files in your sandbox.",
			func(ctx context.Context, _ tools.Env, in sbListInput) (string, error) { return list(ctx, in) }),
	}
	if s.Run.Downloader() != nil {
		dl := tools.NewFunc("sandbox_download",
			"Download a file (PDF, spreadsheet, CSV, data file, wordlist…) from a public URL into your sandbox, of any size. "+
				"checks it against the domain rules and records it as a source: cite it with the returned source_id. Counts toward the web call budget. "+
				"Downloading over a file only replaces it if you read that file first.",
			func(ctx context.Context, env tools.Env, in sbDownloadInput) (string, error) {
				p := fpath(strings.TrimSpace(in.Path))
				named := p != "" && !strings.HasSuffix(p, "/")
				probe := m.probe(who)
				if named {
					// Refuse an overwrite before spending a download on it.
					if err := s.Files.BeforeWrite(ctx, "sandbox:"+agentID, p, probe); err != nil {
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
						if err := s.Files.BeforeWrite(ctx, "sandbox:"+agentID, p, probe); err != nil {
							return "", err
						}
					}
					dest := p
					if !strings.HasPrefix(dest, "/") {
						dest = "/workspace/" + dest
					}
					got, id, err := tools.StreamDownload(ctx, s.Run.Downloader(), env, in.URL, dest,
						func(cmd string) (tools.ShellResult, error) {
							return shellResult(m.nativeRun(ctx, set, s.Run.ProjectID(), who, cmd, tools.StreamTimeoutSec))
						},
						func(max int) (string, bool) {
							res, err := m.sv.Read(ctx, sandbox.ReadRequest{Who: who, Path: dest, MaxBytes: max})
							if err != nil || res.Binary {
								return "", false
							}
							return res.Text, true
						})
					if err != nil {
						return "", err
					}
					s.Files.Written(ctx, "sandbox:"+agentID, dest, probe)
					return tools.ToJSON(map[string]any{"path": dest, "source_id": id, "url": got.FinalURL, "content_type": got.ContentType, "size": got.Size}), nil
				}
				d, err := s.Run.Downloader().Download(ctx, env, in.URL)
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
					if err := s.Files.BeforeWrite(ctx, "sandbox:"+agentID, p, probe); err != nil {
						return "", err
					}
				}
				saved, err := m.sv.Write(ctx, sandbox.WriteRequest{Who: who, Limits: lim, Path: p, Data: d.Data})
				if err != nil {
					return "", err
				}
				s.Files.Written(ctx, "sandbox:"+agentID, saved, probe)
				return tools.ToJSON(map[string]any{"path": saved, "source_id": d.SourceID, "url": d.URL, "content_type": d.ContentType, "size": len(d.Data)}), nil
			})
		ts = append(ts, tools.WithBudget(s.Run.Budget(), dl)...)
	}
	if s.Run.ProjectID() != "" && (!native || m.host != nil) {
		ts = append(ts, m.installTool(s))
	}
	if s.Role == prompts.Commander {
		ts = append(ts, m.projectTools(s)...)
	}
	if s.Role == prompts.Leader {
		if _, together := s.Run.Peers(); together || s.Run.KnowledgeBase() {
			ts = append(ts, m.projectTools(s)...)
		}
	}
	if s.Run.KnowledgeBase() && s.Role == prompts.Researcher {
		ts = append(ts, tools.NewFunc("sandbox_import",
			"Copy a team NAS file found by kb_search (from an earlier, finished mission) into /workspace/kb/.",
			func(ctx context.Context, _ tools.Env, in sbImportInput) (string, error) {
				run, p, ok := strings.Cut(strings.TrimSpace(in.Ref), ":")
				if !ok {
					return "", errors.New("ref must look like <run_id>:/nas/<path>, as returned by kb_search")
				}
				archived, err := m.st.ListArchivedTeamRuns(ctx, s.Run.ProjectID())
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
				probe := m.probe(who)
				if err := s.Files.BeforeWrite(ctx, "sandbox:"+agentID, dst, probe); err != nil {
					return "", err
				}
				saved, err := m.sv.Import(ctx, sandbox.ImportRequest{Who: who, Limits: lim, FromRun: run, Path: p})
				if err != nil {
					return "", err
				}
				s.Files.Written(ctx, "sandbox:"+agentID, saved, probe)
				return "已复制到 " + saved, nil
			}))
	}
	return ts
}

// nativeRunDesc describes sandbox_run in native mode: the host itself.
func nativeRunDesc(nasLine string) string {
	return "Run a shell command on the host machine itself, under your team's account: no sandbox and no isolation, with every command " +
		"installed there and its network. It starts in your workspace directory ($WORKSPACE, which the file tools call /workspace); " +
		"the team directory is $NAS (also ./nas; the file tools call it /nas), and /workspace/… and /nas/… work in commands and in scripts as they do in the file tools. " +
		"/tmp is yours too (tmp/ in your workspace, the file tools see it as /tmp as well), and so is your home directory: nobody else sees it, and it lasts as long as this task. " +
		"The tools installed in ~/.local are there but cannot be changed; pip install --user and venvs work. " +
		"Other users' files and the platform itself are on this machine too: leave them alone." + nasLine
}

// sandboxRunDesc describes sandbox_run: the container image's sh and what is
// installed in it.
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
