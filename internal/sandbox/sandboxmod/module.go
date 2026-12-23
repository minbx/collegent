// Package sandboxmod gives agents their computers as a module: the
// sandbox_* tools and the leader's view of the team NAS, the prompt lines
// about them, native mode (commands on the host itself) and, for the
// platform, the run's shared directory (module.Computers). Images, in the
// same package, is view_image. The sandbox package is the service both use.
package sandboxmod

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/toolcfg"
)

// Service is the sandbox service.
type Service interface {
	Status(ctx context.Context) sandbox.Status
	Exec(ctx context.Context, r sandbox.ExecRequest) (sandbox.ExecResult, error)
	Read(ctx context.Context, r sandbox.ReadRequest) (sandbox.ReadResult, error)
	Write(ctx context.Context, r sandbox.WriteRequest) (string, error)
	Delete(ctx context.Context, r sandbox.DeleteRequest) error
	List(ctx context.Context, r sandbox.ListRequest) ([]sandbox.Entry, error)
	Import(ctx context.Context, r sandbox.ImportRequest) (string, error)
	Search(ctx context.Context, r sandbox.SearchRequest) ([]sandbox.SearchHit, error)
	Tools(ctx context.Context, r sandbox.ToolsRequest) (sandbox.ToolsResult, error)
	Release(ctx context.Context, run string) error
	CopyNAS(ctx context.Context, from, to string) (int, error)
}

// Store finds the project's runs whose files an agent may see.
type Store interface {
	// ListArchivedTeamRuns: those of finished missions.
	ListArchivedTeamRuns(ctx context.Context, project string) ([]core.ArchivedRun, error)
	ListRuns(ctx context.Context, project string, limit int) ([]core.Run, error)
	// What agents installed for their project (install.go).
	AddProjectTool(ctx context.Context, t core.ProjectTool) (core.ProjectTool, error)
	ListProjectTools(ctx context.Context, project string) ([]core.ProjectTool, error)
	DeleteProjectTool(ctx context.Context, project, id string) error
}

// Module is the agents' computers.
type Module struct {
	sv       Service
	host     NativeHost
	st       Store
	settings func() core.ToolSettings
	log      *slog.Logger
	http     module.HTTP // set by Routes
	// installing: one change of a project's tools at a time.
	mu         sync.Mutex
	installing map[string]*sync.Mutex
}

var _ module.Computers = (*Module)(nil)

// New: host runs native mode's commands (nil: no native mode); settings are
// the tool settings as they are now, for work outside any run.
func New(sv Service, host NativeHost, st Store, settings func() core.ToolSettings, log *slog.Logger) *Module {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Module{sv: sv, host: host, st: st, settings: settings, log: log}
}

func (m *Module) ID() string { return "sandbox" }

// accessOf is what a role may do on the computers; ok is false for roles
// that have none.
func accessOf(r prompts.Role) (a sandbox.Access, ok bool) {
	switch r {
	case prompts.Researcher, prompts.Commander:
		return sandbox.AccessSolo, true
	case prompts.Member, prompts.Leader:
		return sandbox.AccessMember, true
	}
	return "", false
}

func settingsOf(r module.Run) core.ToolSettings {
	if t := r.Tools(); t != nil {
		return t.Settings
	}
	return core.ToolSettings{}
}

func limitsOf(s core.ToolSettings) sandbox.Limits {
	return sandbox.Limits{MemoryMB: s.SandboxMemoryMB, CPUs: s.SandboxCPUs, TimeoutSec: s.SandboxTimeoutSec, DiskMB: s.SandboxDiskMB, MaxContainers: s.SandboxMaxActive}
}

// Ready reports whether a new run's agents get sandboxes, and records the
// container runtime in the run's snapshot.
func (m *Module) Ready(ctx context.Context, snap *core.ToolSnapshot) bool {
	if snap == nil || !snap.Settings.SandboxEnabled {
		return false
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st := m.sv.Status(sctx)
	if !st.Available {
		m.log.Warn("sandboxes enabled but unavailable; this run has none", "err", st.Error)
		return false
	}
	snap.SandboxRuntime = st.Runtime
	if snap.Settings.SandboxMode == toolcfg.SandboxModeNative {
		if m.host == nil || snap.Settings.NativeComputer == "" || snap.Settings.NativeDataDir == "" {
			m.log.Warn("native sandbox mode without a host computer or data directory; this run has no sandboxes")
			return false
		}
		snap.SandboxRuntime = "native:" + snap.Settings.NativeComputer
	}
	return true
}

func (m *Module) ReadShared(ctx context.Context, r module.Run, agent, p string, max int) (string, []byte, error) {
	res, err := m.sv.Read(ctx, sandbox.ReadRequest{Who: sandbox.Who{Run: r.ID(), Agent: agent, Access: sandbox.AccessNASRead}, Path: p, MaxBytes: max, Raw: true})
	return res.Path, res.Data, err
}

func (m *Module) WriteShared(ctx context.Context, r module.Run, agent, p string, data []byte) (string, error) {
	return m.sv.Write(ctx, sandbox.WriteRequest{Who: memberOf(r, agent), Limits: limitsOf(settingsOf(r)), Path: p, Data: data})
}

func (m *Module) DeleteShared(ctx context.Context, r module.Run, agent, p string) error {
	return m.sv.Delete(ctx, sandbox.DeleteRequest{Who: memberOf(r, agent), Path: p})
}

func memberOf(r module.Run, agent string) sandbox.Who {
	return sandbox.Who{Run: r.ID(), Agent: agent, Access: sandbox.AccessMember}
}

func (m *Module) Attach(ctx context.Context, r module.Run, agent, p string, data []byte) error {
	who := sandbox.Who{Run: r.ID(), Agent: agent, Access: sandbox.AccessSolo}
	if agent == "" {
		who = memberOf(r, "member-1")
	}
	lim := limitsOf(settingsOf(r))
	if lim.DiskMB > 0 { // 0: no limit
		lim.DiskMB = max(lim.DiskMB, 100)
	}
	_, err := m.sv.Write(ctx, sandbox.WriteRequest{Who: who, Limits: lim, Path: p, Data: data})
	return err
}

func (m *Module) CopyShared(ctx context.Context, from, to string) (int, error) {
	return m.sv.CopyNAS(ctx, from, to)
}

func (m *Module) SearchShared(ctx context.Context, runs []string, q string, limit int) ([]module.ArchivedFile, error) {
	hits, err := m.sv.Search(ctx, sandbox.SearchRequest{Runs: runs, Query: q, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]module.ArchivedFile, 0, len(hits))
	for _, h := range hits {
		out = append(out, module.ArchivedFile{Run: h.Run, Path: h.Path, Excerpt: h.Excerpt})
	}
	return out, nil
}

// usedKey marks a conversation whose current reply ran a command.
type usedKey struct{}

// ReplyEnded ends what the Commander's commands left running and gives up
// its computer; the next command starts it again, with its files.
func (m *Module) ReplyEnded(ctx context.Context, r module.Run) {
	if used, _ := r.Value(usedKey{}).(bool); !used {
		return
	}
	r.SetValue(usedKey{}, false)
	if err := m.sv.Release(ctx, r.ID()); err != nil {
		m.log.Warn("release the commander's computer", "conversation", r.ID(), "err", err)
	}
	m.FinishRun(ctx, r)
}

func (m *Module) Release(ctx context.Context, runID string) error { return m.sv.Release(ctx, runID) }

func (m *Module) ToolTraits() []module.ToolTrait {
	return []module.ToolTrait{
		{Name: "sandbox_run", Group: "computer", Kind: module.KindCommand, Catalog: "在自己的沙箱里运行命令（Python、数据处理、解析 PDF 等），不能联网。"},
		{Name: "sandbox_write_file", Group: "computer", Kind: module.KindWrite, Catalog: "在沙箱里写文件（/workspace 或团队 NAS /nas）。"},
		{Name: "sandbox_read_file", Group: "computer", Kind: module.KindRead, ReadOnly: true, Catalog: "读沙箱里的文件。"},
		{Name: "sandbox_list_files", Group: "computer", Kind: module.KindList, ReadOnly: true, Catalog: "列出沙箱里的文件。"},
		{Name: "sandbox_download", Group: "computer", Kind: module.KindDownload, Catalog: "由平台下载文件（PDF、表格等）放进沙箱，记为来源，计入调用次数。"},
		{Name: "sandbox_import", Group: "computer", Progress: "从知识库导入了一个文件", Catalog: "把知识库里以前团队 NAS 上的文件复制到自己的沙箱（只给单独做任务的智能体；团队由队长用 project_import）。"},
		{Name: "install_tools", Group: "computer", Progress: "装了工具", Catalog: "从系统的官方软件源给本项目装命令行工具：只有本项目的智能体看得到，主机不受影响；装了什么见「工具 › 沙箱」。"},
		{Name: "project_files", Group: "leader", ReadOnly: true, Progress: "看了项目里其他团队的文件", Catalog: "查找本项目其他团队的文件：队长能看已经交付的和一起做任务的，主智能体能看全部；队员没有。"},
		{Name: "project_read_file", Group: "leader", ReadOnly: true, Progress: "读了其他团队的一个文件", Catalog: "队长读其他团队的文件（只读）。"},
		{Name: "project_import", Group: "leader", Progress: "从其他团队引进了一个文件", Catalog: "队长把其他团队的文件复制到本队 NAS，平台记下来源；主智能体复制到自己的电脑上查看。"},
		// Leaders read the NAS with these before they had computers of their
		// own; no longer given, but on record in earlier runs.
		{Name: "nas_list", Kind: module.KindList, ReadOnly: true},
		{Name: "nas_read", Kind: module.KindRead, ReadOnly: true},
	}
}

func (m *Module) PromptLine(s module.Seat) string {
	l := line(s.Role, s.Run.Sandbox())
	if s.Role == prompts.Leader && l != "" && !s.Run.KnowledgeBase() {
		if _, together := s.Run.Peers(); !together {
			return leaderLine
		}
	}
	return l
}

func (m *Module) PreviewLine(r prompts.Role) string { return line(r, true) }

func line(r prompts.Role, on bool) string {
	switch r {
	case prompts.Leader:
		if !on {
			return ""
		}
		return leaderLine + projectLine
	case prompts.Member:
		return computerLine(on, true)
	case prompts.Researcher:
		return computerLine(on, false)
	}
	return ""
}

// computerLine tells members and single researchers about their sandbox.
func computerLine(on, team bool) string {
	if !on {
		return ""
	}
	l := "\n- 你有一台自己的电脑（沙箱）：sandbox_run 运行命令（Python、pandas、pdfplumber、matplotlib 等，还有 Node.js 和无头 Chromium + Playwright），sandbox_write_file / sandbox_read_file / sandbox_list_files 管理文件，工作目录 /workspace。它不能联网：需要 PDF、表格、数据文件时用 sandbox_download 下载（下载的文件也是可引用的来源）。用它核对数字、解析文件、做计算，不要凭心算。" +
		"\n- 写程序、网页或游戏时，写完要真正运行起来检查效果，不能只看代码推断：脚本就运行并看输出；网页和游戏用 webshot 在浏览器里打开、按步骤操作并截图（sandbox_run 里执行 webshot --help 看用法），它会打印页面的报错。只做过静态检查、没有实际运行看过的，汇报时要明确说没验证。"
	if team {
		l += "团队共享的 NAS 挂在 /nas：要给队友或队长看的整理结果、表格、图放到 /nas，并在白板或汇报里说明路径。"
	}
	l += "改一个已有文件前先用 sandbox_read_file 读过它：工具层强制先读后写，没读过就写会被拒绝；读完之后文件又被别人改过，写入也会被拒绝（重新读再改）。新建文件不需要先读。"
	return l
}

// leaderLine tells the leader what its computer is for.
const leaderLine = "\n- 你也有一台自己的电脑（沙箱），用来验收：sandbox_run 运行命令，sandbox_read_file / sandbox_list_files 看文件；团队共享的 NAS 挂在 /nas，你能读也能写。队员说跑通了、算出来了，关键的结果自己跑一遍再认，别只看汇报。写代码、做调研这些活还是派给队员；发现他们的文件有问题，让他们改，不要替他们改。"

// projectLine tells the leader about the other teams' files.
const projectLine = "\n- 本项目其他团队交付的文件只有你能看，队员看不到：project_files 查找，project_read_file 读，队里用得上的用 project_import 复制到 /nas，再告诉队员用哪个文件。那是别人的成果，用之前先核对。"

// fileMissing reports whether a read failed because the file is not there.
func fileMissing(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sandbox.ErrNotFound) {
		return true
	}
	var se *sandbox.ServiceError
	return errors.As(err, &se) && se.Status == http.StatusNotFound
}

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// maxHashBytes: how much of a file a probe reads to hash it.
const maxHashBytes = 64 << 20

// probe hashes a file in an agent's sandbox.
func (m *Module) probe(who sandbox.Who) module.Probe {
	return func(ctx context.Context, p string) (module.FileState, error) {
		res, err := m.sv.Read(ctx, sandbox.ReadRequest{Who: who, Path: p, MaxBytes: maxHashBytes, Raw: true})
		if err == nil {
			return module.FileState{Path: res.Path, Exists: true, Hash: hashBytes(res.Data), Size: res.Size}, nil
		}
		if fileMissing(err) {
			return module.FileState{}, nil
		}
		// Too large to read whole: keep the size, give up on the hash.
		small, err2 := m.sv.Read(ctx, sandbox.ReadRequest{Who: who, Path: p, MaxBytes: 1024})
		if err2 != nil {
			if fileMissing(err2) {
				return module.FileState{}, nil
			}
			return module.FileState{}, err
		}
		return module.FileState{Path: small.Path, Exists: true, Size: small.Size}, nil
	}
}
