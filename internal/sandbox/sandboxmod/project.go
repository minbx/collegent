package sandboxmod

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/tools"
)

// The files of a project's other teams. A project is one large workspace in
// which every member has a small one: members see their own computer and
// their team's NAS; the leader also sees what other teams have delivered,
// and brings in what the team can use; the Commander sees every run.
//
// A leader never sees unfinished work of teams it does not work with: a
// finished mission is delivered, and in a mission done together (collab,
// split; the reviewed teams of a review) the others' files are open while
// it goes on, as their boards are. Teams in a contest see nothing of each
// other until it is over.

// source is a run whose files the caller may see.
type source struct {
	Run    string `json:"run_id"`
	Task   string `json:"task"`
	Team   string `json:"team,omitempty"`   // the Commander only: teams meet without names
	Status string `json:"status,omitempty"` // the Commander, and "working" for a run still going
}

// maxSources caps the runs one call looks through.
const maxSources = 200

func (m *Module) sources(ctx context.Context, s module.Seat) ([]source, error) {
	if s.Role == prompts.Commander {
		runs, err := m.st.ListRuns(ctx, s.Run.ProjectID(), maxSources)
		if err != nil {
			return nil, err
		}
		var out []source
		for _, r := range runs {
			if r.Kind != core.RunTeam {
				continue
			}
			task := r.Label
			if task == "" {
				task = tools.ClipLine(r.Prompt, 60)
			}
			out = append(out, source{Run: r.ID, Task: task, Team: r.TeamName, Status: string(r.Status)})
		}
		return out, nil
	}
	var out []source
	peers, _ := s.Run.Peers()
	for _, p := range peers {
		out = append(out, source{Run: p.Run, Task: "和你们一起做这个任务的团队 " + p.Name, Status: "working"})
	}
	if !s.Run.KnowledgeBase() {
		return out, nil // this mission starts without earlier results
	}
	done, err := m.st.ListArchivedTeamRuns(ctx, s.Run.ProjectID())
	if err != nil {
		return nil, err
	}
	for _, a := range done {
		if len(out) >= maxSources {
			break
		}
		if a.RunID != s.Run.ID() {
			out = append(out, source{Run: a.RunID, Task: a.MissionTitle})
		}
	}
	return out, nil
}

// find checks a ref (<run_id>:/nas/<path>) against what the caller may see.
func (m *Module) find(ctx context.Context, s module.Seat, ref string) (source, string, error) {
	run, p, ok := strings.Cut(strings.TrimSpace(ref), ":")
	if !ok || !strings.HasPrefix(path.Clean("/"+strings.TrimPrefix(p, "/")), "/nas/") {
		return source{}, "", errors.New("ref must look like <run_id>:/nas/<path>, as project_files and kb_search give it")
	}
	src, err := m.source(ctx, s, run)
	return src, path.Clean("/" + strings.TrimPrefix(p, "/")), err
}

func (m *Module) source(ctx context.Context, s module.Seat, run string) (source, error) {
	all, err := m.sources(ctx, s)
	if err != nil {
		return source{}, err
	}
	for _, x := range all {
		if x.Run == run {
			return x, nil
		}
	}
	return source{}, errors.New("you cannot see that run's files: its task is not finished, it is a competing team's, or it is not in this project")
}

// readerOf reads another run's NAS, and nothing else of it.
func readerOf(run string) sandbox.Who {
	return sandbox.Who{Run: run, Agent: "leader", Access: sandbox.AccessNASRead}
}

type projectFilesInput struct {
	Query string `json:"query,omitempty" jsonschema:"description=Find files by name or content (keywords). Leave out to see which runs there are"`
	RunID string `json:"run_id,omitempty" jsonschema:"description=List the shared files of this run"`
}

type projectReadInput struct {
	Ref      string `json:"ref" jsonschema:"required" jsonschema_description:"A file as project_files or kb_search gives it: <run_id>:/nas/<path>"`
	MaxChars int    `json:"max_chars,omitempty" jsonschema:"description=Default 20000"`
}

type projectImportInput struct {
	Ref string `json:"ref" jsonschema:"required" jsonschema_description:"A file as project_files or kb_search gives it: <run_id>:/nas/<path>"`
	To  string `json:"to,omitempty" jsonschema_description:"Where it goes on your team's NAS (default /nas/imported/<file name>)"`
}

// projectTools look into the other teams' files: all three for a leader;
// project_files for the Commander, who reads with read_run_file, and a copy
// on its own computer to work through one with programs.
func (m *Module) projectTools(s module.Seat) []tools.Tool {
	about := "Look through the files other teams of this project have delivered (their shared folders): find them by query, or list one run's. " +
		"Of teams working on this task together with yours you also see the files in progress; of competing teams, none. Only you as the leader can see them, your members cannot."
	if s.Role == prompts.Commander {
		about = "Look through the shared folders of every team run in this project, those still going included: find files by query (name or content), or list one run's. " +
			"Read one with read_run_file. While teams compete, do not tell one what you saw of another."
	}
	files := tools.NewFunc("project_files", about, func(ctx context.Context, _ tools.Env, in projectFilesInput) (string, error) {
		return m.projectFiles(ctx, s, in)
	})
	if s.Role == prompts.Commander {
		if !s.Run.Sandbox() {
			return []tools.Tool{files}
		}
		return []tools.Tool{files, m.lookAtFile(s)}
	}
	return []tools.Tool{files,
		tools.NewFunc("project_read_file", "Read a text file of another team in this project, found with project_files or kb_search.",
			func(ctx context.Context, _ tools.Env, in projectReadInput) (string, error) {
				src, p, err := m.find(ctx, s, in.Ref)
				if err != nil {
					return "", err
				}
				limit := in.MaxChars
				if limit <= 0 {
					limit = 20000
				}
				res, err := m.sv.Read(ctx, sandbox.ReadRequest{Who: readerOf(src.Run), Path: p, MaxBytes: min(limit*4, 1<<20)})
				if err != nil {
					return "", err
				}
				out := map[string]any{"ref": src.Run + ":" + p, "task": src.Task, "size": res.Size}
				if res.Binary {
					out["binary"], out["note"] = true, "binary file; bring it over with project_import and process it with a program"
					return tools.ToJSON(out), nil
				}
				text, clipped := tools.Clip(res.Text, limit)
				out["truncated"], out["content"] = res.Truncated || clipped, text
				return tools.ToJSON(out), nil
			}),
		tools.NewFunc("project_import", "Copy a file of another team in this project into your team's NAS, so your members can use it. The platform records where it came from. "+
			"It is another team's work: check it before you build on it.",
			func(ctx context.Context, _ tools.Env, in projectImportInput) (string, error) {
				src, p, err := m.find(ctx, s, in.Ref)
				if err != nil {
					return "", err
				}
				to := strings.TrimSpace(in.To)
				if to == "" || strings.HasSuffix(to, "/") {
					to = strings.TrimSuffix(to, "/")
					if to == "" {
						to = "/nas/imported"
					}
					to += "/" + path.Base(p)
				}
				key, shared := s.Files.NASKey(to, false)
				if !shared {
					return "", errors.New("to must be a path on your team's NAS: /nas/…")
				}
				if err := s.Files.GuardHandWrite(ctx, key); err != nil {
					return "", err
				}
				who := memberOf(s.Run, s.AgentID)
				ns, probe := "sandbox:"+s.AgentID, m.probe(who)
				if err := s.Files.BeforeWrite(ctx, ns, to, probe); err != nil {
					return "", err
				}
				saved, err := m.sv.Import(ctx, sandbox.ImportRequest{Who: who, Limits: limitsOf(settingsOf(s.Run)), FromRun: src.Run, Path: p, To: to})
				if err != nil {
					return "", err
				}
				s.Files.Written(ctx, ns, saved, probe)
				s.Files.SetOrigin(key, module.MadeByImport, "「"+tools.ClipLine(src.Task, 60)+"」"+p)
				return "已复制到 " + saved + "，来自" + "「" + src.Task + "」。队员现在可以用这个路径读它。", nil
			})}
}

// lookAtFile gives the Commander a copy of a run's file on its own computer:
// it can take it apart there, and the team's file stays as it is.
func (m *Module) lookAtFile(s module.Seat) tools.Tool {
	return tools.NewFunc("project_import", "Copy a shared file of any run in this project onto your own computer, to look at it with programs (sandbox_run). The team's file is not touched.",
		func(ctx context.Context, _ tools.Env, in lookInput) (string, error) {
			src, p, err := m.find(ctx, s, in.Ref)
			if err != nil {
				return "", err
			}
			who := sandbox.Who{Run: s.Run.ID(), Agent: s.AgentID, Access: sandbox.AccessSolo}
			// By run, so files of the same name do not replace each other.
			to := "/workspace/runs/" + src.Run + p
			saved, err := m.sv.Import(ctx, sandbox.ImportRequest{Who: who, Limits: limitsOf(settingsOf(s.Run)), FromRun: src.Run, Path: p, To: to})
			if err != nil {
				return "", err
			}
			s.Files.Read(ctx, "sandbox:"+s.AgentID, saved, m.probe(who))
			return "已复制到你的电脑：" + saved + "，来自「" + src.Task + "」（" + src.Team + "）。", nil
		})
}

type lookInput struct {
	Ref string `json:"ref" jsonschema:"required" jsonschema_description:"A file as project_files or kb_search gives it: <run_id>:/nas/<path>"`
}

func (m *Module) projectFiles(ctx context.Context, s module.Seat, in projectFilesInput) (string, error) {
	if run := strings.TrimSpace(in.RunID); run != "" {
		src, err := m.source(ctx, s, run)
		if err != nil {
			return "", err
		}
		es, err := m.sv.List(ctx, sandbox.ListRequest{Who: readerOf(run), Path: "/nas"})
		if err != nil {
			return "", err
		}
		type file struct {
			Ref  string `json:"ref"`
			Size int64  `json:"size"`
		}
		files := []file{}
		for _, e := range es {
			if !e.Dir {
				files = append(files, file{run + ":" + e.Path, e.Size})
			}
		}
		return tools.ToJSON(map[string]any{"run": src, "files": files}), nil
	}
	all, err := m.sources(ctx, s)
	if err != nil {
		return "", err
	}
	if len(all) == 0 {
		return "这个项目里还没有你能看的其他团队的文件。", nil
	}
	q := strings.TrimSpace(in.Query)
	if q == "" {
		const show = 40
		out := map[string]any{"runs": all[:min(len(all), show)]}
		if len(all) > show {
			out["note"] = fmt.Sprintf("只列出最近 %d 个，共 %d 个；用 query 按关键词找", show, len(all))
		}
		return tools.ToJSON(out), nil
	}
	by := map[string]source{}
	ids := make([]string, 0, len(all))
	for _, x := range all {
		by[x.Run] = x
		ids = append(ids, x.Run)
	}
	hits, err := m.sv.Search(ctx, sandbox.SearchRequest{Runs: ids, Query: q, Limit: 20})
	if err != nil {
		return "", err
	}
	type hit struct {
		Ref     string `json:"ref"`
		Task    string `json:"task"`
		Team    string `json:"team,omitempty"`
		Status  string `json:"status,omitempty"`
		Excerpt string `json:"excerpt,omitempty"`
	}
	out := []hit{}
	for _, h := range hits {
		x := by[h.Run]
		out = append(out, hit{h.Run + ":" + h.Path, x.Task, x.Team, x.Status, h.Excerpt})
	}
	if len(out) == 0 {
		return "没有找到相关的文件。不填 query 可以看有哪些任务，再用 run_id 列它的文件。", nil
	}
	return tools.ToJSON(map[string]any{"files": out}), nil
}
