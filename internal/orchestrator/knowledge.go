package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"multiagent/internal/core"
	"multiagent/internal/kb"
	"multiagent/internal/store"
	"multiagent/internal/tools"
)

// kbStore is the slice of the store the knowledge-base tools need. It is
// deliberately separate from Store: most test doubles have no kb tables, and a
// store without them simply has no knowledge base (the tools then say so).
type kbStore interface {
	ListKBSearchCandidates(ctx context.Context, projectID string, kinds []store.KBKind, p store.Principal, limit int) ([]store.KBSearchCandidate, error)
	GetEntryByRef(ctx context.Context, ref string) (store.KBRecord, error)
	FindEntryBySourceRef(ctx context.Context, sourceRef string) (store.KBRecord, error)
	CanReadKBEntry(ctx context.Context, e store.KBRecord, p store.Principal) (bool, error)
	ListKBSources(ctx context.Context, entryID string) ([]store.KBSourceRef, error)
}

var _ kbStore = (*store.Store)(nil)

// teamMemberStore is the one write a team run needs at start-up; see
// recordTeamMembership.
type teamMemberStore interface {
	UpsertTeamMember(ctx context.Context, teamID, userID, role string) error
}

var _ teamMemberStore = (*store.Store)(nil)

type memoWriteInput struct {
	Content string `json:"content" jsonschema:"required,description=What you want to remember"`
}

// kbSearchInput is what kb_search accepts. There is deliberately no
// include_body: the body is only ever handed out by kb_read.
type kbSearchInput struct {
	Query string `json:"query" jsonschema:"required,description=What to look for (keywords in any language)"`
	// Alternatives: the same need in other words. Two people pick the same
	// word for a thing less than one time in five (Furnas et al. 1987), and an
	// earlier team wrote its lessons in its own words; asking the searcher to
	// spell out synonyms is query expansion by the model itself (Query2doc,
	// Wang et al. 2023).
	Alternatives []string `json:"alternatives,omitempty" jsonschema_description:"The same need in other words (up to 8): synonyms, the general technique, the other language (Chinese/English) and concrete names. An entry matches if it matches any of them. Example for 存档死锁: deadlock, 锁顺序, 事务, FOR UPDATE, 并发写入"`
	// Topics: the searcher names the CWE groupings of its own problem, the
	// same list lessons are tagged with, so the two meet whatever their words
	// (controlled vocabulary, as MeSH is for MEDLINE and PubMed).
	Topics    []string `json:"topics,omitempty" jsonschema_description:"Topics of your problem from the list in the tool description (up to 3), by name or id, e.g. 交互设计 or CWE-411. An entry tagged with one of them is found even when its words differ from yours"`
	Kinds     []string `json:"kinds,omitempty" jsonschema_description:"Entry kinds: lesson, summary, progress, note, detail, conv_summary. Default lesson+summary+progress; note is only searched when named explicitly"`
	Scope     string   `json:"scope,omitempty" jsonschema_description:"auto (everything the caller may read, default), project, team, agent or commander"`
	Since     string   `json:"since,omitempty" jsonschema:"description=Only entries created on or after this date (YYYY-MM-DD or RFC3339). Exclusive with until and days"`
	Until     string   `json:"until,omitempty" jsonschema:"description=Only entries created on or before this date (YYYY-MM-DD or RFC3339). Exclusive with since and days"`
	Days      int      `json:"days,omitempty" jsonschema:"description=Only entries from the last N days. Exclusive with since and until"`
	MissionID string   `json:"mission_id,omitempty" jsonschema:"description=Only entries belonging to this mission (uuid)"`
	Limit     int      `json:"limit,omitempty" jsonschema:"description=Maximum results (default 8; at most 20)"`
}

// kbSearchHit is one result: metadata plus a short excerpt, never the body.
type kbSearchHit struct {
	Ref      string  `json:"ref"`
	Title    string  `json:"title"`
	Kind     string  `json:"kind"`
	Scope    string  `json:"scope"`
	Excerpt  string  `json:"excerpt"`
	Mission  string  `json:"mission,omitempty"`
	Finished bool    `json:"finished"`
	Score    float64 `json:"score"`
	// FromProject identifies where a foreign entry was written, not its sharing
	// status. The Commander can find unshared entries (except other projects'
	// unreviewed lessons); other agents cannot.
	FromProject string `json:"from_project,omitempty"`
	// Topics: the entry's topic tags, "CWE-411 资源加锁问题".
	Topics    []string  `json:"topics,omitempty"`
	CreatedAt time.Time `json:"-"`
}

// kbFileHit is a NAS file of an earlier, finished mission (the same files
// sandbox_import can copy). Files are tiny and stay outside the entry list.
type kbFileHit struct {
	Ref     string `json:"ref"`
	Path    string `json:"path"`
	Mission string `json:"mission,omitempty"`
	Team    string `json:"team,omitempty"`
	Excerpt string `json:"excerpt,omitempty"`
}

type kbSearchOutput struct {
	Query     string        `json:"query"`
	Kinds     []string      `json:"kinds"`
	Results   []kbSearchHit `json:"results"`
	Files     []kbFileHit   `json:"files,omitempty"`
	FilesNote string        `json:"files_note,omitempty"`
	Note      string        `json:"note,omitempty"`
}

// kbReadInput is what kb_read accepts.
type kbReadInput struct {
	Ref         string `json:"ref" jsonschema:"required" jsonschema_description:"Entry reference: kb_<32hex>, note:<uuid>, run:<uuid> or mission:<uuid>"`
	Offset      int    `json:"offset,omitempty" jsonschema:"description=Rune offset to start at (default 0)"`
	MaxChars    int    `json:"max_chars,omitempty" jsonschema_description:"Maximum runes to return (default 8000, hard cap 16000)"`
	ExpectScope string `json:"expect_scope,omitempty" jsonschema:"description=Optional assertion: return forbidden unless the entry is in this scope (project/team/agent/commander)"`
}

type kbReadOutput struct {
	Ref        string              `json:"ref"`
	Title      string              `json:"title,omitempty"`
	Kind       string              `json:"kind,omitempty"`
	Scope      string              `json:"scope,omitempty"`
	Text       string              `json:"text"`
	Truncated  bool                `json:"truncated"`
	NextOffset int                 `json:"next_offset,omitempty"`
	Status     string              `json:"status"`
	Sources    []store.KBSourceRef `json:"sources,omitempty"`
	Error      string              `json:"error,omitempty"`
	Note       string              `json:"note,omitempty"`
}

// kbMaxBytes caps one kb_search response: metadata only, so 8 KB is generous.
const kbMaxBytes = 8 << 10

// memos keeps each agent's private memos for one run.
type memos struct {
	mu sync.Mutex
	by map[string][]core.Memo
}

// ownTools are the per-agent tools every research agent gets: a private
// memo, and knowledge-base search/read when the mission allows it.
func (r *Runner) ownTools(rs *runState, agentID string) []tools.Tool {
	ts := []tools.Tool{
		tools.NewFunc("memo_write",
			"Write a private memo to yourself (working notes, hunches, things to check). Nobody else on the team can read it; "+
				"post what the team should know on the whiteboard instead.",
			func(ctx context.Context, _ tools.Env, in memoWriteInput) (string, error) {
				content := strings.TrimSpace(in.Content)
				if content == "" {
					return "", errors.New("content must not be empty")
				}
				m, err := r.store.InsertMemo(ctx, core.Memo{RunID: rs.id, AgentID: agentID, Content: content})
				if err != nil {
					return "", err
				}
				rs.memos.mu.Lock()
				if rs.memos.by == nil {
					rs.memos.by = map[string][]core.Memo{}
				}
				rs.memos.by[agentID] = append(rs.memos.by[agentID], m)
				n := len(rs.memos.by[agentID])
				rs.memos.mu.Unlock()
				rs.emit(agentID, 0, core.EvMemoWritten, core.MemoWrittenPayload{Memo: m})
				return "已记下（你的第 " + strconv.Itoa(n) + " 条备忘）", nil
			}),
		tools.NewFunc("memo_read", "Read your own private memos from this run.",
			func(context.Context, tools.Env, struct{}) (string, error) {
				rs.memos.mu.Lock()
				defer rs.memos.mu.Unlock()
				out := []string{}
				for _, m := range rs.memos.by[agentID] {
					out = append(out, m.Content)
				}
				return tools.ToJSON(map[string]any{"memos": out}), nil
			}),
	}
	if rs.mission.UseKB {
		project := rs.mission.ProjectID
		c := kbCaller{rs: rs, agentID: agentID, project: func() string { return project }}
		ts = append(ts, r.kbSearchTool(c), r.kbReadTool(c))
	}
	if len(rs.skills) > 0 {
		ts = append(ts, r.skillReadTool(rs, agentID))
	}
	return ts
}

// kbCaller is who uses the knowledge-base tools: an agent of a run, or the
// Commander (reveal: it reads every scope and learns which team wrote what).
type kbCaller struct {
	rs      *runState // nil for the Commander
	agentID string
	convID  string        // the Commander's conversation
	project func() string // the project the caller works in
	reveal  bool
}

// kbCommander is the Commander of one conversation as a knowledge-base caller.
func kbCommander(convID string, cs *chatState) kbCaller {
	return kbCaller{agentID: "commander", convID: convID, project: func() string { return cs.project }, reveal: true}
}

// kbPrincipal is the §5.1 table as code: the Commander is its own principal
// (it has no runs row), every other agent is the run/team/agent triple.
func kbPrincipal(rs *runState, agentID string, reveal bool) store.Principal {
	if reveal {
		return store.Principal{IsCommander: true}
	}
	if rs == nil {
		return store.Principal{AgentID: agentID}
	}
	return store.Principal{RunID: rs.id, TeamID: rs.teamID, AgentID: agentID, Role: rs.roleOf(agentID)}
}

// kbAccessLogger is the store's kb_access_log writer; a store without it
// (most test doubles) simply keeps no log.
type kbAccessLogger interface {
	LogKBAccess(ctx context.Context, a store.KBAccess) error
}

var _ kbAccessLogger = (*store.Store)(nil)

// logKBAccess records one kb_search or kb_read (00033), so that whether the
// knowledge base is used at all can be measured instead of assumed. A failed
// write never fails the tool call.
func (r *Runner) logKBAccess(ctx context.Context, c kbCaller, a store.KBAccess) {
	l, ok := r.store.(kbAccessLogger)
	if !ok {
		return
	}
	a.AgentID = c.agentID
	if c.project != nil {
		a.ProjectID = c.project()
	}
	if c.reveal {
		a.AsRole, a.ConversationID = "commander", c.convID
	} else {
		a.AsRole = "agent"
		switch {
		case c.rs == nil:
		case c.rs.conv:
			a.ConversationID = c.rs.id
		default:
			a.RunID, a.TeamID = c.rs.id, c.rs.teamID
		}
	}
	if err := l.LogKBAccess(context.WithoutCancel(ctx), a); err != nil && r.log != nil {
		r.log.Warn("knowledge-base access log", "action", a.Action, "err", err)
	}
}

// roleOf is the seat role of one agent in this run ("" when unknown: a
// conversation, or a runState built by hand in a test). It is p_role in
// kb_can_read: only a leader may read its teammates' personal libraries.
func (rs *runState) roleOf(agentID string) string {
	if rs == nil || len(rs.agentRoles) == 0 {
		return ""
	}
	return rs.agentRoles[agentID]
}

// kbSearchTool returns metadata and excerpts, using bodies only for matching.
// ListKBSearchCandidates enforces scope permissions and gives only the Commander
// a global project range; ordinary agents stay in their project plus shares.
func (r *Runner) kbSearchTool(c kbCaller) tools.Tool {
	rs, agentID, project, reveal := c.rs, c.agentID, c.project, c.reveal
	visibility := "Search entries you may read within your project, plus project-level entries a person shared with every project. "
	if reveal {
		visibility = "As the Commander, search knowledge-base entries across all projects and scopes, including unshared ones, for platform bootstrapping; other projects' lessons appear once a person has reviewed them. Your own project's entries rank first. "
	}
	return tools.NewFunc("kb_search",
		"Search the knowledge base. By default it returns lessons and summaries (kinds lesson+summary+progress): ref, title, kind, scope, a short excerpt, mission, finished and score — never the body. "+
			visibility+
			"Call kb_read(ref) for the text. Entries of kind note are searched only when kinds names them explicitly. Missions still in progress are never included. "+
			"Earlier teams wrote in their own words: pass alternatives (synonyms, the general technique, Chinese and English terms) so their entries are found. "+
			"Results with from_project were written in another project: this field identifies origin, not sharing status. Consider the entry's original domain when applying it. "+
			"Lessons are tagged with topics from two lists: MITRE's CWE View-699 for kinds of software weakness, and ACM's Computing Classification System for everything else in computing (interaction design, accessibility, visualization, computing applied to other fields). Pass the topics of your problem too, by name or id (e.g. 交互设计, CWE-411):\n"+kbTopicHint+"\n"+
			"To cite something you find here, web_fetch its source URL in this run.",
		func(ctx context.Context, _ tools.Env, in kbSearchInput) (string, error) {
			q := strings.TrimSpace(in.Query)
			if q == "" {
				return "", errors.New("query must not be empty")
			}
			phrasings := []string{q}
			for _, a := range in.Alternatives {
				if a = strings.TrimSpace(a); a != "" && len(phrasings) < 9 {
					phrasings = append(phrasings, a)
				}
			}
			topics, unknownTopics := kb.ValidTopics(in.Topics, 3)
			kinds, err := kbSearchKinds(in.Kinds)
			if err != nil {
				return "", err
			}
			scope := strings.ToLower(strings.TrimSpace(in.Scope))
			switch scope {
			case "", "auto":
				scope = ""
			case "project", "team", "agent", "commander":
			default:
				return "", errors.New("scope must be auto, project, team, agent or commander")
			}
			since, until, err := kbWindow(in, time.Now())
			if err != nil {
				return "", err
			}
			missionID := strings.TrimSpace(in.MissionID)
			if missionID != "" && !kbUUIDRe.MatchString(missionID) {
				return "", errors.New("mission_id must be a uuid")
			}
			limit := in.Limit
			if limit <= 0 {
				limit = 8
			}
			limit = min(limit, 20)

			ks, ok := r.store.(kbStore)
			if !ok {
				return "", errors.New("this store has no knowledge base")
			}
			cands, err := ks.ListKBSearchCandidates(ctx, project(), kinds, kbPrincipal(rs, agentID, reveal), 500)
			if err != nil {
				return "", err
			}
			res := kbSearchOutput{Query: q, Kinds: kbKindNames(kinds), Results: []kbSearchHit{}}
			for _, c := range cands {
				if scope != "" && string(c.Scope) != scope {
					continue
				}
				if missionID != "" && c.MissionID != missionID {
					continue
				}
				if since != nil && c.CreatedAt.Before(*since) {
					continue
				}
				if until != nil && c.CreatedAt.After(*until) {
					continue
				}
				// Every paragraph of the body counts, not only its first 200
				// characters (where a summary has only its header).
				// The best of the query and its alternatives.
				var score float64
				var excerpt string
				matchText := kbMatchText(c)
				for _, p := range phrasings {
					if s, ex := kb.MatchSpans(p, c.Title, matchText); s > score {
						score, excerpt = s, ex
					}
				}
				// A shared topic counts as a match of its own: the entry
				// is about the same kind of problem in other words.
				if shared := sharedTopics(topics, c.Topics); shared > 0 {
					score += kbTopicScore * float64(shared)
					if excerpt == "" {
						excerpt = bodyLead(c.Body)
					}
				}
				if score <= 0 {
					continue
				}
				mission := c.MissionTitle
				if mission == "" {
					mission = c.MissionID
				}
				res.Results = append(res.Results, kbSearchHit{
					Ref: c.Ref, Title: c.Title, Kind: string(c.Kind), Scope: string(c.Scope),
					Excerpt: clipRunes(strings.TrimSpace(excerpt), 200),
					Mission: mission, Finished: c.FinishedAt != nil,
					Score: float64(int(score*1000+0.5)) / 1000, CreatedAt: c.CreatedAt,
				})
				if c.ProjectID != project() {
					res.Results[len(res.Results)-1].FromProject = c.ProjectName
				}
				for _, t := range c.Topics {
					res.Results[len(res.Results)-1].Topics = append(res.Results[len(res.Results)-1].Topics, kb.TopicLabel(t))
				}
			}
			sort.SliceStable(res.Results, func(i, j int) bool {
				if res.Results[i].Score != res.Results[j].Score {
					return res.Results[i].Score > res.Results[j].Score
				}
				return res.Results[i].CreatedAt.After(res.Results[j].CreatedAt)
			})
			if len(res.Results) > limit {
				res.Results = res.Results[:limit]
			}
			files, ferr := r.kbFiles(ctx, project(), q, limit, reveal)
			if ferr != nil && r.log != nil {
				r.log.Warn("knowledge-base file search", "err", ferr)
			}
			for _, f := range files {
				h := kbFileHit{}
				h.Ref, _ = f["ref"].(string)
				h.Path, _ = f["path"].(string)
				h.Mission, _ = f["mission"].(string)
				h.Team, _ = f["team"].(string)
				h.Excerpt, _ = f["excerpt"].(string)
				res.Files = append(res.Files, h)
			}
			if len(res.Files) > 0 {
				res.FilesNote = "files from earlier teams' NAS; members with a sandbox can copy one with sandbox_import(ref)"
			}
			if len(res.Results) == 0 && len(res.Files) == 0 {
				res.Note = "知识库里没有相关条目"
			}
			if len(unknownTopics) > 0 {
				res.Note = strings.TrimSpace(res.Note + " 不在主题表里、已忽略的 topics：" + strings.Join(unknownTopics, "、"))
			}
			res = kbTrim(res)
			hits := make([]string, 0, len(res.Results))
			cross := false
			for _, h := range res.Results {
				hits = append(hits, h.Ref)
				cross = cross || h.FromProject != ""
			}
			r.logKBAccess(ctx, c, store.KBAccess{
				Action: "search", Query: strings.Join(append(phrasings, topics...), " | "), HitRefs: hits, CrossProject: cross,
			})
			return tools.ToJSON(res), nil
		})
}

// kbReadTool opens one entry by ref. Truncation is normal (next_offset says
// where to continue), a missing original is a tombstone, and permission is
// re-judged by kb_can_read on every call — never cached.
func (r *Runner) kbReadTool(c kbCaller) tools.Tool {
	rs, agentID, reveal := c.rs, c.agentID, c.reveal
	return tools.NewFunc("kb_read",
		"Read one knowledge-base entry by ref (kb_<32hex>, note:<uuid>, run:<uuid> or mission:<uuid>). Returns text, title, truncated, next_offset, status and sources. "+
			"Long entries are paged by rune: truncation is not an error, pass next_offset as offset to continue. A ref whose original is gone returns status=tombstone; an entry you may not read returns forbidden.",
		func(ctx context.Context, _ tools.Env, in kbReadInput) (string, error) {
			ref := strings.TrimSpace(in.Ref)
			if !kbReadRefRe.MatchString(ref) {
				return "", errors.New("ref must be kb_<32hex>, note:<uuid>, run:<uuid> or mission:<uuid>")
			}
			expect := strings.ToLower(strings.TrimSpace(in.ExpectScope))
			switch expect {
			case "", "project", "team", "agent", "commander":
			default:
				return "", errors.New("expect_scope must be project, team, agent or commander")
			}
			offset := in.Offset
			if offset < 0 {
				offset = 0
			}
			maxChars := in.MaxChars
			if maxChars <= 0 {
				maxChars = 8000
			}
			maxChars = min(maxChars, 16000)

			ks, ok := r.store.(kbStore)
			if !ok {
				return "", errors.New("this store has no knowledge base")
			}
			var e store.KBRecord
			var err error
			// logRead records the outcome; e is the zero record when ref
			// resolved to nothing.
			logRead := func(result string) {
				a := store.KBAccess{Action: "read", EntryRef: ref, Result: result}
				if e.Ref != "" {
					a.EntryRef, a.EntryScope = e.Ref, e.Scope
					a.CrossScope = reveal && e.Scope != store.KBScopeCommander
					if c.project != nil {
						p := c.project()
						a.CrossProject = p != "" && e.ProjectID != "" && e.ProjectID != p
					}
				}
				r.logKBAccess(ctx, c, a)
			}
			if strings.HasPrefix(ref, "kb_") {
				e, err = ks.GetEntryByRef(ctx, ref)
			} else {
				e, err = ks.FindEntryBySourceRef(ctx, ref)
			}
			if errors.Is(err, store.ErrNotFound) {
				logRead("tombstone")
				return tools.ToJSON(kbReadOutput{Ref: ref, Status: "tombstone", Note: "ref 不存在或原文已不存在（tombstone）"}), nil
			}
			if err != nil {
				return "", err
			}
			// Permission is judged here, on every call, and before anything
			// about the body or the sources is revealed.
			allowed, err := ks.CanReadKBEntry(ctx, e, kbPrincipal(rs, agentID, reveal))
			if err != nil {
				return "", err
			}
			if !allowed || (expect != "" && string(e.Scope) != expect) {
				logRead("forbidden")
				return tools.ToJSON(kbReadOutput{Ref: ref, Status: "forbidden", Error: "forbidden", Note: "无权读取该条目"}), nil
			}
			if !strings.HasPrefix(ref, "kb_") {
				srcs, err := ks.ListKBSources(ctx, e.ID)
				if err != nil {
					return "", err
				}
				for _, s := range srcs {
					if s.Ref == ref && !s.Live {
						logRead("tombstone")
						return tools.ToJSON(kbReadOutput{Ref: ref, Status: "tombstone", Note: "原文已删除（tombstone）"}), nil
					}
				}
			}
			runes := []rune(e.Body)
			if offset > len(runes) {
				offset = len(runes)
			}
			end := offset + maxChars
			if end > len(runes) {
				end = len(runes)
			}
			out := kbReadOutput{
				Ref: e.Ref, Title: e.Title, Kind: string(e.Kind), Scope: string(e.Scope),
				Text: string(runes[offset:end]), Truncated: end < len(runes), Status: string(e.Status),
			}
			if out.Truncated {
				out.NextOffset = end
			}
			if e.Status != store.KBStatusActive {
				out.Note = "条目状态为 " + string(e.Status)
			}
			srcs, err := ks.ListKBSources(ctx, e.ID)
			if err != nil {
				return "", err
			}
			out.Sources = srcs
			logRead("ok")
			return tools.ToJSON(out), nil
		})
}

// kbUUIDRe is the uuid shape used by note:/run:/mission: references.
var kbUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// kbReadRefRe accepts exactly the four reference shapes kb_read resolves.
var kbReadRefRe = regexp.MustCompile(`^(kb_[0-9a-f]{32}|(note|run|mission):[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$`)

// kbSearchKinds applies the default: lesson+summary+progress; note only when
// named. It accepts both kinds:["note"] and kinds:["summary,progress"].
func kbSearchKinds(raw []string) ([]store.KBKind, error) {
	if len(raw) == 0 {
		return []store.KBKind{store.KBKindLesson, store.KBKindSummary, store.KBKindProgress}, nil
	}
	seen := map[store.KBKind]bool{}
	var out []store.KBKind
	for _, v := range raw {
		for _, part := range strings.Split(v, ",") {
			k := store.KBKind(strings.ToLower(strings.TrimSpace(part)))
			if k == "" {
				continue
			}
			switch k {
			case store.KBKindLesson, store.KBKindSummary, store.KBKindProgress, store.KBKindNote, store.KBKindDetail, store.KBKindConvSummary:
			default:
				return nil, fmt.Errorf("unknown kind %q (use lesson, summary, progress, note, detail or conv_summary)", k)
			}
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("kinds must not be empty")
	}
	return out, nil
}

func kbKindNames(kinds []store.KBKind) []string {
	out := make([]string, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, string(k))
	}
	return out
}

// kbWindow turns since/until/days into a half-open time window. The three are
// mutually exclusive: a caller that sends two of them gets an error rather
// than a guess.
func kbWindow(in kbSearchInput, now time.Time) (*time.Time, *time.Time, error) {
	n := 0
	if strings.TrimSpace(in.Since) != "" {
		n++
	}
	if strings.TrimSpace(in.Until) != "" {
		n++
	}
	if in.Days > 0 {
		n++
	}
	if n > 1 {
		return nil, nil, errors.New("since, until and days are mutually exclusive: pick one")
	}
	if in.Days > 0 {
		t := now.AddDate(0, 0, -in.Days)
		return &t, nil, nil
	}
	var since, until *time.Time
	if s := strings.TrimSpace(in.Since); s != "" {
		t, err := kbParseTime(s, false)
		if err != nil {
			return nil, nil, err
		}
		since = &t
	}
	if s := strings.TrimSpace(in.Until); s != "" {
		t, err := kbParseTime(s, true)
		if err != nil {
			return nil, nil, err
		}
		until = &t
	}
	if since != nil && until != nil && until.Before(*since) {
		return nil, nil, errors.New("until must not be before since")
	}
	return since, until, nil
}

func kbParseTime(s string, endOfDay bool) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			if layout == "2006-01-02" && endOfDay {
				t = t.Add(24*time.Hour - time.Nanosecond)
			}
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid date %q (use YYYY-MM-DD or RFC3339)", s)
}

// clipRunes cuts s to at most n runes, keeping the tail marker out of the
// contract: the excerpt is simply shorter.
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// kbTrim keeps the whole response under kbMaxBytes by dropping the lowest
// ranked results (then files) until it fits. Metadata only, so this is rare.
func kbTrim(res kbSearchOutput) kbSearchOutput {
	for {
		b, _ := json.MarshalIndent(res, "", "  ")
		if len(b) <= kbMaxBytes {
			return res
		}
		if len(res.Results) > 0 {
			res.Results = res.Results[:len(res.Results)-1]
			continue
		}
		if len(res.Files) > 0 {
			res.Files = res.Files[:len(res.Files)-1]
			continue
		}
		return res
	}
}

// kbTopicScore is what one shared topic adds to an entry's score: about as
// much as a good lexical match, so a lesson on the same kind of problem in
// other words ranks next to one that shares the searcher's words.
const kbTopicScore = 0.5

// kbTopicHint is the topic list for the kb_search description, short form.
var kbTopicHint = kb.TopicHint()

// sharedTopics counts the topics two lists have in common.
func sharedTopics(a, b []string) int {
	n := 0
	for _, x := range a {
		for _, y := range b {
			if x == y {
				n++
				break
			}
		}
	}
	return n
}

// bodyLead is the first non-empty, non-heading line of a body.
func bodyLead(body string) string {
	for _, l := range strings.Split(body, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#-*"))
		if l != "" {
			return l
		}
	}
	return ""
}

// kbMatchText is what kb_search matches an entry against: its body, plus the
// other phrasings the lesson hook put in a mission summary's meta (a lesson
// carries them in its body already).
func kbMatchText(c store.KBSearchCandidate) string {
	var meta struct {
		OtherPhrasings []string `json:"other_phrasings"`
	}
	if len(c.Meta) == 0 || json.Unmarshal(c.Meta, &meta) != nil || len(meta.OtherPhrasings) == 0 {
		return c.Body
	}
	return c.Body + "\n别的场景可能这样说：" + strings.Join(meta.OtherPhrasings, "；")
}
