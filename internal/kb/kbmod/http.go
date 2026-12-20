package kbmod

// The knowledge base as a place a person can open and look inside: the sandbox
// draws a library building, this file is what the screen behind it reads.
//
// Two GETs read the library, with how often agents met each entry (counted
// from kb_access_log, which kb_search / kb_read write); the one write is an
// admin sharing an entry with every project.
//
// Permission starts from the one database function the whole design agrees on
// (§5.6), but this screen is a person, not an agent: a signed-in user browsing
// the library sees all of it. The principal built here therefore sets
// store.Principal.BypassKBScope and the queries skip the kb_can_read predicate.
// Being signed in is still the only gate: both routes stay behind `viewer`, so
// anonymous callers get 401. The agent tools kb_search / kb_read build their own
// principals, never this one, and remain bound by kb_can_read.
//
// Note that ProjectFilter is deliberately NOT used: it only checks
// that a project exists, so any signed-in user could ask for any project's rows.
// Here ?project= is a narrowing filter, never an authorisation.

//
// The routes:
//
//	GET  /api/kb/search?q=               archived whiteboard notes matching q
//	GET  /api/kb/topics                  the topic vocabulary
//	GET  /api/kb/entries                 the library (viewer)
//	GET  /api/kb/entries/{ref}           one entry with its sources (viewer)
//	POST /api/kb/entries/{ref}/share     share with every project (admin)
//	POST /api/kb/entries/{ref}/review    mark a lesson reviewed (admin)

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/kb"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/store"
)

func (m *Module) Routes(mux *http.ServeMux, h module.HTTP) {
	m.http = h
	mux.HandleFunc("GET /api/kb/search", h.Viewer(m.searchKB))
	mux.HandleFunc("GET /api/kb/topics", h.Viewer(m.kbTopics))
	mux.HandleFunc("GET /api/kb/entries", h.Viewer(m.listKBEntries))
	mux.HandleFunc("GET /api/kb/entries/{ref}", h.Viewer(m.getKBEntry))
	mux.HandleFunc("POST /api/kb/entries/{ref}/share", h.Admin(m.shareKBEntry))
	mux.HandleFunc("POST /api/kb/entries/{ref}/review", h.Admin(m.reviewKBEntry))
}

// searchKB is the knowledge-base search the agents' kb_search tool uses.
func (m *Module) searchKB(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		module.WriteJSON(w, http.StatusOK, []KBHit{})
		return
	}
	project, ok := m.http.ProjectFilter(w, r)
	if !ok {
		return
	}
	entries, err := m.st.ListArchivedNotes(r.Context(), project, 5000)
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	out := []KBHit{}
	for _, h := range kb.Search(entries, q, 30) {
		out = append(out, KBHit{Entry: h.Entry, Score: h.Score})
	}
	module.WriteJSON(w, http.StatusOK, out)
}

const (
	kbListDefaultLimit = 200
	kbListMaxLimit     = 500
)

// kbRefRe accepts what this endpoint will look at. A kb_ ref is the only thing
// that can resolve to a kb_entries row; the other prefixes are accepted at the
// door because they are legal references elsewhere in the design (§0.5) — they
// simply resolve to "not found here" rather than to a 400.
var kbRefRe = regexp.MustCompile(`^(kb_[0-9a-f]{32}|(note|memo|run|mission|src|file):[0-9a-fA-F-]{1,500})$`)

// listKBEntries serves GET /api/kb/entries.
//
// Query: project (uuid or empty = every project), kind (repeatable and/or comma
// separated, default summary,progress,note), scope, q (title substring, case
// insensitive), archived (active = the default shelf / only = knowledge whose
// team was deleted / all), limit (default 200, max 500), offset.
func (m *Module) listKBEntries(w http.ResponseWriter, r *http.Request, u auth.User) {
	q := r.URL.Query()
	f := store.KBListFilter{
		ProjectID: strings.TrimSpace(q.Get("project")),
		Query:     strings.TrimSpace(q.Get("q")),
	}
	if f.ProjectID == "all" {
		f.ProjectID = ""
	}
	if f.ProjectID != "" && !looksLikeUUID(f.ProjectID) {
		module.WriteErr(w, http.StatusBadRequest, "project is not a valid uuid")
		return
	}

	kinds, ok := parseKBKinds(q["kind"])
	if !ok {
		module.WriteErr(w, http.StatusBadRequest, "kind must be lesson/summary/progress/note/detail/conv_summary")
		return
	}
	f.Kinds = kinds

	scope := strings.TrimSpace(q.Get("scope"))
	if scope != "" {
		switch store.KBScope(scope) {
		case store.KBScopeProject, store.KBScopeTeam, store.KBScopeAgent, store.KBScopeCommander:
			f.Scope = store.KBScope(scope)
		default:
			module.WriteErr(w, http.StatusBadRequest, "scope must be project/team/agent/commander")
			return
		}
	}

	// archived: active (default) lists only live rows; only lists the archived
	// ones (a deleted team's knowledge, 00029); all lists both.
	archived, ok := parseKBArchived(q.Get("archived"))
	if !ok {
		module.WriteErr(w, http.StatusBadRequest, "archived must be active/only/all")
		return
	}
	f.Archived = archived

	// shared: only lists what was shared with every project (from any
	// project); not lists what was not, the entries to review for sharing.
	switch v := strings.TrimSpace(q.Get("shared")); v {
	case "", "only", "not":
		f.Shared = v
	default:
		module.WriteErr(w, http.StatusBadRequest, "shared must be only/not")
		return
	}
	// review=pending: only what no person has reviewed yet (00034), the
	// lessons waiting for a share-or-keep decision.
	switch v := strings.TrimSpace(q.Get("review")); v {
	case "", "pending":
		f.Review = v
	default:
		module.WriteErr(w, http.StatusBadRequest, "review must be pending")
		return
	}

	f.Limit = kbListDefaultLimit
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("limit"))); err == nil && v > 0 {
		f.Limit = v
	}
	if f.Limit > kbListMaxLimit {
		f.Limit = kbListMaxLimit
	}
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("offset"))); err == nil && v > 0 {
		f.Offset = v
	}

	p := principalForUser(u)
	rows, total, err := m.st.ListKBEntries(r.Context(), f, p)
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	out := KBEntryList{
		Entries: make([]KBEntrySummary, 0, len(rows)),
		Total:   total,
		Limit:   f.Limit,
		Offset:  f.Offset,
	}
	for _, e := range rows {
		out.Entries = append(out.Entries, KBEntrySummary{
			Ref: e.Ref, Title: e.Title, Kind: string(e.Kind), Scope: string(e.Scope),
			ProjectID: e.ProjectID, TeamID: e.TeamID, TokenCount: e.TokenCount,
			Status: string(e.Status), SourceCount: e.SourceCount,
			CreatedAt:  e.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
			Meta:       json.RawMessage(e.Meta),
			SharedAt:   fmtTimePtr(e.SharedAt),
			ReviewedAt: fmtTimePtr(e.ReviewedAt),
			Topics:     e.Topics,
		})
	}
	refs := make([]string, 0, len(out.Entries))
	for _, e := range out.Entries {
		refs = append(refs, e.Ref)
	}
	usage, err := m.st.KBUsageByRef(r.Context(), refs)
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	for i := range out.Entries {
		if u, ok := usage[out.Entries[i].Ref]; ok {
			out.Entries[i].Usage = &u
		}
	}
	out.Truncated = f.Offset+len(out.Entries) < total
	module.WriteJSON(w, http.StatusOK, out)
}

// shareKBEntry lets an admin share an entry with every project (or take it
// back). A person decides, as a consulting firm strips client-specific
// material before work becomes reusable across clients; agents never share.
func (m *Module) shareKBEntry(w http.ResponseWriter, r *http.Request, u auth.User) {
	ref := strings.TrimSpace(r.PathValue("ref"))
	if !kbRefRe.MatchString(ref) || !strings.HasPrefix(ref, "kb_") {
		module.WriteErr(w, http.StatusBadRequest, "Invalid ref")
		return
	}
	var in KBShareRequest
	if !module.DecodeBody(w, r, &in) {
		return
	}
	rec, err := m.st.SetKBShared(r.Context(), ref, u.ID, in.Shared)
	switch {
	case errors.Is(err, store.ErrNotFound):
		module.WriteErr(w, http.StatusNotFound, "Entry not found")
		return
	case errors.Is(err, store.ErrKBNotShareable):
		module.WriteErr(w, http.StatusBadRequest, "Only active project-level entries can be shared (team, personal and main-agent entries cannot)")
		return
	case err != nil:
		m.http.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, map[string]any{"ref": rec.Ref, "shared_at": rec.SharedAt})
}

// reviewKBEntry lets an admin record that an entry was looked at and stays in
// its project (00034): the other answer to a lesson waiting for review besides
// sharing it.
func (m *Module) reviewKBEntry(w http.ResponseWriter, r *http.Request, u auth.User) {
	ref := strings.TrimSpace(r.PathValue("ref"))
	if !kbRefRe.MatchString(ref) || !strings.HasPrefix(ref, "kb_") {
		module.WriteErr(w, http.StatusBadRequest, "Invalid ref")
		return
	}
	rec, err := m.st.MarkKBReviewed(r.Context(), ref, u.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		module.WriteErr(w, http.StatusNotFound, "Entry not found")
		return
	case errors.Is(err, store.ErrKBNotShareable):
		module.WriteErr(w, http.StatusBadRequest, "Only active project-level entries need review")
		return
	case err != nil:
		m.http.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, map[string]any{"ref": rec.Ref, "reviewed_at": rec.ReviewedAt})
}

// fmtTimePtr formats an optional timestamp the way this file does ("" = nil).
func fmtTimePtr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05Z07:00")
}

// getKBEntry serves GET /api/kb/entries/{ref}: the body plus its sources.
//
// Order matters and mirrors kb_read (§5.2 row 5): read the row by ref, then ask
// kb_can_read. A malformed ref is a client error; a well-formed ref that is not
// in kb_entries is a 404. The web principal bypasses the predicate (any signed-in
// person may open any entry); the 403 branch stays for principals that do not
// bypass it and still reveals nothing about the body.
func (m *Module) getKBEntry(w http.ResponseWriter, r *http.Request, u auth.User) {
	ref := strings.TrimSpace(r.PathValue("ref"))
	if !kbRefRe.MatchString(ref) {
		module.WriteErr(w, http.StatusBadRequest, "Invalid ref")
		return
	}
	e, err := m.st.GetEntryByRef(r.Context(), ref)
	if errors.Is(err, store.ErrNotFound) {
		module.WriteErr(w, http.StatusNotFound, "Knowledge base entry not found")
		return
	}
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	p := principalForUser(u)
	ok, err := m.st.CanReadKBEntry(r.Context(), e, p)
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	if !ok {
		module.WriteErr(w, http.StatusForbidden, "You are not allowed to view this entry")
		return
	}
	sources, err := m.st.ListKBSources(r.Context(), e.ID)
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	out := KBEntryDetail{
		Entry: KBEntryFull{
			Ref: e.Ref, ID: e.ID, Title: e.Title, Kind: string(e.Kind), Scope: string(e.Scope),
			ProjectID: e.ProjectID, TeamID: e.TeamID, AgentID: e.AgentID,
			OwnerUserID: e.OwnerUserID, RunID: e.RunID, MissionID: e.MissionID,
			Body: e.Body, TokenCount: e.TokenCount, Status: string(e.Status),
			Searchable: e.Searchable, DedupeKey: e.DedupeKey, FoldedInto: e.FoldedInto,
			SupersededBy: e.SupersededBy,
			Meta:         json.RawMessage(e.Meta),
			CreatedAt:    e.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
			UpdatedAt:    e.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
		},
		Sources: make([]KBSourceRef, 0, len(sources)),
	}
	if e.CompressedAt != nil {
		out.Entry.CompressedAt = e.CompressedAt.UTC().Format("2006-01-02T15:04:05Z07:00")
	}
	out.Entry.SharedAt = fmtTimePtr(e.SharedAt)
	out.Entry.ReviewedAt = fmtTimePtr(e.ReviewedAt)
	out.Entry.Topics = e.Topics
	for _, src := range sources {
		out.Sources = append(out.Sources, KBSourceRef{Kind: src.Kind, Ref: src.Ref, Live: src.Live})
		if !src.Live {
			out.Degraded = true
		}
	}
	// An entry that is no longer the live version is also "degraded": the reader
	// should know it was superseded or archived rather than current.
	if e.Status != store.KBStatusActive {
		out.Degraded = true
	}
	usage, err := m.st.KBUsageByRef(r.Context(), []string{e.Ref})
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	out.Usage = usage[e.Ref]
	module.WriteJSON(w, http.StatusOK, out)
}

// parseKBArchived validates ?archived= (00029). "" means the default shelf and
// is kept as "" so the store sees "the caller said nothing"; anything else that
// is not one of the three names is a client error, never silently the default.
func parseKBArchived(raw string) (string, bool) {
	switch v := strings.ToLower(strings.TrimSpace(raw)); v {
	case "", "active", "only", "all":
		return v, true
	default:
		return "", false
	}
}

// principalForUser is the HTTP-request row of the design's §5.1 table: a person,
// never the Commander (that one is an agent, see below). BypassKBScope is set
// because these handlers are the human-facing library pages: any signed-in user
// sees every entry, while kb_can_read keeps governing what an agent may retrieve
// for that same user (kb_search / kb_read build their own principals).
func principalForUser(u auth.User) store.Principal {
	return store.Principal{UserID: u.ID, IsAdmin: u.Role == auth.RoleAdmin, BypassKBScope: true}
}

// parseKBKinds reads ?kind= from the query. Empty means the default set; both
// ?kind=a&kind=b and ?kind=a,b are accepted.
func parseKBKinds(raw []string) ([]store.KBKind, bool) {
	var names []string
	for _, v := range raw {
		for _, part := range strings.Split(v, ",") {
			if part = strings.TrimSpace(part); part != "" {
				names = append(names, part)
			}
		}
	}
	if len(names) == 0 {
		return []store.KBKind{store.KBKindLesson, store.KBKindSummary, store.KBKindProgress, store.KBKindNote}, true
	}
	out := make([]store.KBKind, 0, len(names))
	for _, n := range names {
		switch store.KBKind(n) {
		case store.KBKindLesson, store.KBKindSummary, store.KBKindProgress, store.KBKindNote,
			store.KBKindDetail, store.KBKindConvSummary:
			out = append(out, store.KBKind(n))
		default:
			return nil, false
		}
	}
	return out, true
}

// looksLikeUUID is a cheap shape check so a typo becomes 400 instead of a
// PostgreSQL 22P02 surfacing as 500.
func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}

// kbTopics serves the topic vocabulary (CWE View-699 and ACM CCS 2012).
func (m *Module) kbTopics(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	out := make([]KBTopic, 0, len(kb.Topics))
	for _, t := range kb.Topics {
		out = append(out, KBTopic{ID: t.ID, Name: t.Name, Zh: t.Zh, Group: t.Group, Vocab: kb.Vocab(t.ID), Href: kb.TopicHref(t.ID)})
	}
	module.WriteJSON(w, http.StatusOK, out)
}
