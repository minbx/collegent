// Package kbmod is the knowledge base as a module: the agents' kb_search
// and kb_read, the line that tells them about it, and the library page's
// routes. What the knowledge base holds (lessons, summaries, whiteboard
// notes) is written by the platform and the lessons module; matching and
// the topic vocabulary are the kb package's.
package kbmod

import (
	"context"
	"log/slog"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// Store is what the knowledge base reads and writes.
type Store interface {
	// The agents' tools.
	ListKBSearchCandidates(ctx context.Context, projectID string, kinds []store.KBKind, p store.Principal, limit int) ([]store.KBSearchCandidate, error)
	GetEntryByRef(ctx context.Context, ref string) (store.KBRecord, error)
	FindEntryBySourceRef(ctx context.Context, sourceRef string) (store.KBRecord, error)
	CanReadKBEntry(ctx context.Context, e store.KBRecord, p store.Principal) (bool, error)
	ListKBSources(ctx context.Context, entryID string) ([]store.KBSourceRef, error)
	LogKBAccess(ctx context.Context, a store.KBAccess) error

	// The library page.
	ListKBEntries(ctx context.Context, f store.KBListFilter, p store.Principal) ([]store.KBListEntry, int, error)
	KBUsageByRef(ctx context.Context, refs []string) (map[string]store.KBUsage, error)
	SetKBShared(ctx context.Context, ref, userID string, shared bool) (store.KBRecord, error)
	MarkKBReviewed(ctx context.Context, ref, userID string) (store.KBRecord, error)
	ListArchivedNotes(ctx context.Context, project string, limit int) ([]core.KBEntry, error)
}

var _ Store = (*store.Store)(nil)

// Module is the knowledge base.
type Module struct {
	st   Store
	log  *slog.Logger
	h    module.Host
	http module.HTTP
}

func New(st Store, log *slog.Logger) *Module {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Module{st: st, log: log}
}

func (m *Module) ID() string { return "kb" }

func (m *Module) Bind(h module.Host) { m.h = h }

// Tools: every agent of a mission that allows it, and the Commander, who
// reads every scope and learns which team wrote what.
func (m *Module) Tools(_ context.Context, s module.Seat) []tools.Tool {
	var c caller
	switch s.Role {
	case prompts.Commander:
		c = caller{run: s.Run, agentID: s.AgentID, reveal: true, files: "read one with read_run_file (the ref is run_id:path)"}
	case prompts.Researcher, prompts.Member, prompts.Leader:
		if !s.Run.KnowledgeBase() {
			return nil
		}
		c = caller{run: s.Run, agentID: s.AgentID, role: seatRole(s.Role), files: fileUse(s.Role)}
	default:
		return nil
	}
	project := s.Run.ProjectID()
	c.project = func() string { return project }
	return []tools.Tool{m.kbSearchTool(c), m.kbReadTool(c)}
}

// fileUse says how a role uses the files of earlier teams; "": it does not
// get them. In a team they are the leader's to look through and bring in, so
// that one person answers for what the team takes over from others.
func fileUse(r prompts.Role) string {
	switch r {
	case prompts.Leader:
		return "read one with project_read_file(ref), bring it into your team's NAS with project_import(ref)"
	case prompts.Researcher:
		return "copy one to your computer with sandbox_import(ref)"
	}
	return ""
}

// seatRole is p_role in kb_can_read: only a leader may read its
// teammates' personal libraries.
func seatRole(r prompts.Role) string {
	switch r {
	case prompts.Leader:
		return string(core.RoleLeader)
	case prompts.Member:
		return string(core.RoleMember)
	case prompts.Researcher:
		return string(core.RoleSolo)
	}
	return ""
}

func (m *Module) PromptLine(s module.Seat) string {
	if !agentRole(s.Role) {
		return ""
	}
	return kbLine(s.Run.KnowledgeBase())
}

func (m *Module) PreviewLine(r prompts.Role) string { return kbLine(agentRole(r)) }

func agentRole(r prompts.Role) bool {
	return r == prompts.Researcher || r == prompts.Member || r == prompts.Leader
}

// kbLine tells agents about the knowledge base when the mission allows it.
func kbLine(useKB bool) string {
	if !useKB {
		return ""
	}
	return "\n- 可以用 kb_search 查知识库：默认只给教训和摘要（lesson/summary/progress：标题、摘录、ref），不含正文；lesson 是以前的任务提炼出的做法，写了问题本质、机制和别的场景下的说法，「依据」后面是平台查到的那些记录的实际结果，用之前自己对照判断；需要细节时用 kb_read(ref) 读原文，长文按 next_offset 分页。note 类条目要显式传 kinds。知识库的内容要当作线索，引用前用 web_fetch 重新读取原网页。"
}

func (m *Module) ToolTraits() []module.ToolTrait {
	return []module.ToolTrait{
		{Name: "kb_search", Group: "all", ReadOnly: true, Progress: "查了知识库", Catalog: catalogSearch},
		{Name: "kb_read", Group: "all", ReadOnly: true, Progress: "读了知识库原文",
			Catalog: "按引用读知识库原文（kb_… / note: / run: / mission:），支持分页；无权限返回 forbidden。"},
	}
}

const catalogSearch = "查知识库：默认只给 summary/progress 的摘要（不含正文）；note 要显式指定 kinds。可在派发时关闭。"

// caller is who uses the knowledge-base tools: an agent of a run, or the
// Commander (reveal: it reads every scope and learns which team wrote what).
type caller struct {
	run     module.Run // the Commander's is its conversation; nil in tests
	agentID string
	role    string        // the seat's role, for p_role
	project func() string // the project the caller works in
	reveal  bool
	files   string // how the caller uses earlier teams' files (fileUse)
}

// principal is the §5.1 table as code: the Commander is its own principal
// (it has no runs row), every other agent is the run/team/agent triple.
func (c caller) principal() store.Principal {
	if c.reveal {
		return store.Principal{IsCommander: true}
	}
	if c.run == nil {
		return store.Principal{AgentID: c.agentID}
	}
	return store.Principal{RunID: c.run.ID(), TeamID: c.run.TeamID(), AgentID: c.agentID, Role: c.role}
}

// logAccess records one kb_search or kb_read (00033), so that whether the
// knowledge base is used at all can be measured instead of assumed. A failed
// write never fails the tool call.
func (m *Module) logAccess(ctx context.Context, c caller, a store.KBAccess) {
	a.AgentID = c.agentID
	if c.project != nil {
		a.ProjectID = c.project()
	}
	switch {
	case c.reveal:
		a.AsRole = "commander"
		if c.run != nil {
			a.ConversationID = c.run.ID()
		}
	default:
		a.AsRole = "agent"
		if c.run != nil {
			a.RunID, a.TeamID = c.run.ID(), c.run.TeamID()
		}
	}
	if err := m.st.LogKBAccess(context.WithoutCancel(ctx), a); err != nil {
		m.log.Warn("knowledge-base access log", "action", a.Action, "err", err)
	}
}
