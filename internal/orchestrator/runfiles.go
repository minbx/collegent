package orchestrator

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/tools"
)

// Files a run produced: the team's NAS and each agent's computer. The
// Commander can look at them, read one, and hand files to the user, which
// puts download links into the conversation.

// RunFileStore is the part of the sandbox service that serves a run's files.
type RunFileStore interface {
	Tree(ctx context.Context, run string) ([]sandbox.Entry, error)
	Raw(ctx context.Context, run, p string) (*http.Response, error)
}

type runFilesInput struct {
	RunID string `json:"run_id" jsonschema:"required"`
}

type readRunFileInput struct {
	RunID string `json:"run_id" jsonschema:"required"`
	Path  string `json:"path" jsonschema:"required" jsonschema_description:"A path from list_run_files, e.g. nas/index.html"`
}

type shareFilesInput struct {
	RunID string   `json:"run_id" jsonschema:"required"`
	Paths []string `json:"paths,omitempty" jsonschema:"description=Paths from list_run_files. Leave empty to give everything in the team's shared folder (nas/)."`
	Note  string   `json:"note,omitempty" jsonschema_description:"One line for the user about what these files are, e.g. which file to open first"`
}

// SharedFile is one file handed to the user in a conversation.
type SharedFile struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// SharedFiles is the result of share_files; the web page shows it as a
// download card.
type SharedFiles struct {
	Shared  bool         `json:"shared"`
	RunID   string       `json:"run_id"`
	Team    string       `json:"team"`
	Files   []SharedFile `json:"files"`
	Note    string       `json:"note,omitempty"`
	Message string       `json:"message"`
}

const maxReadFile = 40 << 10

func (m *ChatManager) fileTools(cs *chatState) []tools.Tool {
	if m.r.files == nil {
		return nil
	}
	return []tools.Tool{
		tools.NewFunc("list_run_files",
			"List the files a run produced: the team's shared folder (nas/…) and each member's computer (agents/<member>/…), with sizes. "+
				"Use it to find what a team delivered.",
			func(ctx context.Context, _ tools.Env, in runFilesInput) (string, error) {
				run, err := m.fileRun(ctx, cs, in.RunID)
				if err != nil {
					return "", err
				}
				es, err := m.r.files.Tree(ctx, run.ID)
				if err != nil {
					return "", fmt.Errorf("could not list files: %w", err)
				}
				names := AgentNames(run)
				origins := m.r.origins(ctx, run.ID)
				type f struct {
					Path  string `json:"path"`
					Size  int64  `json:"size"`
					Owner string `json:"owner"`
					Made  string `json:"made,omitempty"` // shared files: written by hand or produced by a command
				}
				var out []f
				for _, e := range es {
					if e.Dir {
						continue
					}
					x := f{Path: e.Path, Size: e.Size, Owner: ownerOf(e.Path, names)}
					if o, ok := origins[e.Path]; ok {
						x.Made = describeOrigin(o, names)
					}
					out = append(out, x)
				}
				if len(out) == 0 {
					return "这个任务没有留下文件。", nil
				}
				return tools.ToJSON(map[string]any{"run_id": run.ID, "team": run.TeamName, "files": out}), nil
			}),
		tools.NewFunc("read_run_file",
			fmt.Sprintf("Read a text file a run produced (the first %d KB), to check it before handing it over or to answer questions about it.", maxReadFile>>10),
			func(ctx context.Context, _ tools.Env, in readRunFileInput) (string, error) {
				run, err := m.fileRun(ctx, cs, in.RunID)
				if err != nil {
					return "", err
				}
				resp, err := m.r.files.Raw(ctx, run.ID, cleanRunPath(in.Path))
				if err != nil {
					return "", fmt.Errorf("no file %q in this run; use list_run_files", in.Path)
				}
				defer resp.Body.Close()
				b, err := io.ReadAll(io.LimitReader(resp.Body, maxReadFile+1))
				if err != nil {
					return "", err
				}
				if strings.IndexByte(string(b), 0) >= 0 || !utf8.Valid(trimPartialRune(b[:min(len(b), maxReadFile)])) {
					return "这是二进制文件（图片、压缩包等），不能当文本读；可以用 share_files 交给用户。", nil
				}
				s := string(trimPartialRune(b[:min(len(b), maxReadFile)]))
				if len(b) > maxReadFile {
					s += fmt.Sprintf("\n…（只显示前 %d KB）", maxReadFile>>10)
				}
				return s, nil
			}),
		tools.NewFunc("share_files",
			"Hand files a run produced to the user: they appear in this conversation with download links (one by one, or all as a zip). "+
				"Use it whenever the user asks for a team's output, code, documents or images. Leave paths empty to give the team's whole shared folder.",
			func(ctx context.Context, _ tools.Env, in shareFilesInput) (string, error) {
				run, err := m.fileRun(ctx, cs, in.RunID)
				if err != nil {
					return "", err
				}
				es, err := m.r.files.Tree(ctx, run.ID)
				if err != nil {
					return "", fmt.Errorf("could not list files: %w", err)
				}
				byPath := map[string]int64{}
				for _, e := range es {
					if !e.Dir {
						byPath[e.Path] = e.Size
					}
				}
				var picked []SharedFile
				var missing []string
				if len(in.Paths) == 0 {
					for p, size := range byPath {
						if strings.HasPrefix(p, "nas/") {
							picked = append(picked, SharedFile{Path: p, Name: path.Base(p), Size: size})
						}
					}
				}
				for _, p := range in.Paths {
					p = cleanRunPath(p)
					if size, ok := byPath[p]; ok {
						picked = append(picked, SharedFile{Path: p, Name: path.Base(p), Size: size})
						continue
					}
					// a folder: everything under it
					n := 0
					for q, size := range byPath {
						if strings.HasPrefix(q, strings.TrimSuffix(p, "/")+"/") {
							picked = append(picked, SharedFile{Path: q, Name: path.Base(q), Size: size})
							n++
						}
					}
					if n == 0 {
						missing = append(missing, p)
					}
				}
				if len(missing) > 0 {
					return "", fmt.Errorf("not in this run: %s; use list_run_files", strings.Join(missing, ", "))
				}
				if len(picked) == 0 {
					return "", fmt.Errorf("this run has no files to share")
				}
				sort.Slice(picked, func(i, j int) bool { return picked[i].Path < picked[j].Path })
				picked = dedupeShared(picked)
				if len(picked) > 300 {
					picked = picked[:300]
				}
				return tools.ToJSON(SharedFiles{
					Shared: true, RunID: run.ID, Team: run.TeamName, Files: picked, Note: strings.TrimSpace(in.Note),
					Message: fmt.Sprintf("已把 %d 个文件放进对话，用户可以逐个下载或打包下载。不要再把文件内容贴进回复。", len(picked)),
				}), nil
			}),
	}
}

// fileRun loads a run the conversation may see.
func (m *ChatManager) fileRun(ctx context.Context, cs *chatState, id string) (core.Run, error) {
	run, err := m.st.GetRun(ctx, id)
	if err != nil {
		return core.Run{}, fmt.Errorf("unknown run %q", id)
	}
	if cs.project != "" && run.ProjectID != cs.project {
		return core.Run{}, fmt.Errorf("run %q belongs to another project", id)
	}
	return run, nil
}

func cleanRunPath(p string) string {
	p = strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(p)), "/")
	return strings.TrimPrefix(p, "workspace/")
}

func ownerOf(p string, names map[string]string) string {
	parts := strings.Split(p, "/")
	if parts[0] == "nas" {
		return "团队共享"
	}
	if parts[0] == "agents" && len(parts) > 1 {
		if n := names[parts[1]]; n != "" {
			return n
		}
		return parts[1]
	}
	return ""
}

func dedupeShared(fs []SharedFile) []SharedFile {
	out := fs[:0]
	for i, f := range fs {
		if i == 0 || f.Path != fs[i-1].Path {
			out = append(out, f)
		}
	}
	return out
}

// trimPartialRune drops a UTF-8 sequence cut off at the end.
func trimPartialRune(b []byte) []byte {
	for i := 0; i < 3 && len(b) > 0; i++ {
		if utf8.Valid(b) {
			return b
		}
		b = b[:len(b)-1]
	}
	return b
}

// continueNote tells a team what the run it carries on from did: its
// result, what it left open, its milestones and the files it left in /nas.
func (m *ChatManager) continueNote(ctx context.Context, prev core.Run) string {
	label := prev.Label
	if label == "" {
		label = titleFrom(prev.Prompt)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "【接着上一次做】这次任务接着之前「%s」那次的工作（结果：%s）。", label, runOutcome[prev.Status])
	var files []string
	if m.r.files != nil {
		if es, err := m.r.files.Tree(ctx, prev.ID); err == nil {
			for _, e := range es {
				if !e.Dir && strings.HasPrefix(e.Path, "nas/") {
					files = append(files, fmt.Sprintf("- /%s（%s）", e.Path, sizeText(e.Size)))
				}
			}
		}
	}
	if len(files) > 0 {
		b.WriteString("上一次团队共享文件夹里的文件已经复制到你们的 /nas/，请在这些文件的基础上修改或补充，不要从头重写：\n")
		if len(files) > 40 {
			files = append(files[:40], fmt.Sprintf("- ……还有 %d 个文件", len(files)-40))
		}
		b.WriteString(strings.Join(files, "\n"))
		b.WriteString("\n")
	} else {
		b.WriteString("上一次没有在共享文件夹里留下文件。\n")
	}
	if prev.Report != nil {
		fmt.Fprintf(&b, "\n上一次的结果摘要：%s\n", clipLine(prev.Report.Summary, 800))
		if len(prev.Report.OpenQuestions) > 0 {
			b.WriteString("上一次没完成或没核实的：\n")
			for i, q := range prev.Report.OpenQuestions {
				if i == 6 {
					break
				}
				b.WriteString("- " + clipLine(q, 200) + "\n")
			}
		}
	} else if prev.Error != "" {
		fmt.Fprintf(&b, "\n上一次没有交出报告，结束原因：%s\n", clipLine(prev.Error, 200))
	}
	if ms, err := m.st.ListRunMilestones(ctx, prev.ID); err == nil && len(ms) > 0 {
		b.WriteString("上一次的里程碑：\n")
		for _, x := range ms {
			st := map[core.MilestoneStatus]string{core.MilestoneDone: "完成", core.MilestoneInProgress: "进行中", core.MilestoneBlocked: "受阻", core.MilestonePending: "未开始"}[x.Status]
			fmt.Fprintf(&b, "- %s %s：%s\n", x.ID, clipLine(x.Title, 80), st)
		}
	}
	return strings.TrimSpace(b.String())
}

func sizeText(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// maxRawFile: the most of a run file rawFile reads.
const maxRawFile = 32 << 20

func (r *Runner) rawFile(ctx context.Context, run, p string) ([]byte, error) {
	resp, err := r.files.Raw(ctx, run, p)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxRawFile+1))
}
