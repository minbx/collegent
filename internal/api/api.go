// Package api exposes the REST + WebSocket interface used by the web UI.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/orchestrator"
	"github.com/minbx/collegent/internal/plugins"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/runlimits"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/settings"
	"github.com/minbx/collegent/internal/skillpkg"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/vault"
)

type Server struct {
	Store     *store.Store
	Bus       *eventbus.Bus
	Runner    *orchestrator.Runner
	Endpoints *settings.Registry
	Chats     *orchestrator.ChatManager
	Tools     *toolcfg.Manager
	Sandbox   *sandbox.Client
	Prompts   *prompts.Manager
	Layers    *prompts.Layers
	Remote    *remote.Manager
	Plugins   *plugins.Manager
	Vault     *vault.Manager
	Limits    *runlimits.Store // per-run turn / time limits, editable in the settings page
	Log       *slog.Logger
	// SkillGitHub fetches skill folders from GitHub for import; nil means github.com.
	SkillGitHub *skillpkg.GitHub

	loginLimiter *auth.Limiter // failures per IP+username
	ipLimiter    *auth.Limiter // failures per IP, across usernames
	setupMu      sync.Mutex
	setupToken   string // non-empty while no user exists
}

const sessionCookie = "ma_session"
const sessionTTL = 30 * 24 * time.Hour

// Init prepares auth state; it logs a one-time setup token when no user
// exists yet.
func (s *Server) Init(ctx context.Context) error {
	s.loginLimiter = auth.NewLimiter(10, 15*time.Minute)
	s.ipLimiter = auth.NewLimiter(50, 15*time.Minute)
	n, err := s.Store.CountUsers(ctx)
	if err != nil {
		return err
	}
	s.failStaleSkillDrafts(ctx)
	if n == 0 {
		tok, _, err := auth.NewToken()
		if err != nil {
			return err
		}
		s.setupToken = tok[:16]
		s.Log.Warn("no users yet: open the web UI and create the admin account with this setup token",
			"setup_token", s.setupToken)
	}
	return nil
}

type handler func(w http.ResponseWriter, r *http.Request, u auth.User)

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	// public
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/auth/status", s.authStatus)
	mux.HandleFunc("POST /api/auth/setup", s.csrf(s.setup))
	mux.HandleFunc("POST /api/auth/login", s.csrf(s.login))
	mux.HandleFunc("POST /api/auth/logout", s.csrf(s.logout))

	// any signed-in user
	viewer := func(h handler) http.HandlerFunc { return s.require(auth.RoleViewer, h) }
	operator := func(h handler) http.HandlerFunc { return s.require(auth.RoleOperator, h) }
	admin := func(h handler) http.HandlerFunc { return s.require(auth.RoleAdmin, h) }

	mux.HandleFunc("POST /api/auth/password", viewer(s.changePassword))
	mux.HandleFunc("GET /api/endpoints", viewer(s.listEndpoints))
	mux.HandleFunc("GET /api/notices/startup", viewer(s.listStartupNotices))
	mux.HandleFunc("GET /api/runs", viewer(s.listRuns))
	mux.HandleFunc("GET /api/runs/{id}", viewer(s.getRun))
	mux.HandleFunc("GET /api/runs/{id}/events", viewer(s.listEvents))
	mux.HandleFunc("GET /api/runs/{id}/files", viewer(s.runFiles))
	mux.HandleFunc("GET /api/runs/{id}/files/raw", viewer(s.runFileRaw))
	mux.HandleFunc("GET /api/runs/{id}/files/zip", viewer(s.runFilesZip))
	mux.HandleFunc("POST /api/runs/{id}/resume", operator(s.resumeRun))
	mux.HandleFunc("POST /api/runs/{id}/replace", operator(s.replaceMember))
	mux.HandleFunc("GET /api/runs/{id}/audits", viewer(s.runAudits))
	mux.HandleFunc("POST /api/runs/{id}/audit", operator(s.startAudit))
	mux.HandleFunc("GET /api/audits", viewer(s.listAudits))
	mux.HandleFunc("GET /api/runs/{id}/scores", viewer(s.runScores))
	mux.HandleFunc("PUT /api/runs/{id}/scores", viewer(s.putScore))       // admins and scorers (checked inside)
	mux.HandleFunc("DELETE /api/runs/{id}/scores", viewer(s.deleteScore)) // one's own score
	mux.HandleFunc("PUT /api/runs/{id}/records/kind", viewer(s.putRecordKind))
	mux.HandleFunc("GET /api/dossier", viewer(s.getDossier))
	mux.HandleFunc("GET /api/dossier/model", viewer(s.getDossierModel))
	mux.HandleFunc("GET /api/ws", viewer(s.websocket))
	mux.HandleFunc("GET /api/teams", viewer(s.listTeams))
	mux.HandleFunc("GET /api/projects", viewer(s.listProjects))
	mux.HandleFunc("GET /api/cost", admin(s.costReport))
	mux.HandleFunc("POST /api/projects", operator(s.createProject))
	mux.HandleFunc("PUT /api/projects/{id}", operator(s.updateProject))
	mux.HandleFunc("GET /api/projects/{id}/auditor", viewer(s.projectAuditor))
	mux.HandleFunc("PUT /api/projects/{id}/auditor", operator(s.setProjectAuditor))
	mux.HandleFunc("DELETE /api/projects/{id}", operator(s.deleteProject))
	mux.HandleFunc("POST /api/teams/{id}/clone", operator(s.cloneTeam))
	mux.HandleFunc("GET /api/missions", viewer(s.listMissions))
	mux.HandleFunc("GET /api/missions/{id}", viewer(s.getMission))
	mux.HandleFunc("POST /api/missions/{id}/lesson", admin(s.rewriteMissionLesson))
	mux.HandleFunc("GET /api/replay", viewer(s.replay))
	mux.HandleFunc("GET /api/kb/search", viewer(s.searchKB))
	// The knowledge base as a browsable place (the sandbox draws it as a library):
	// a metadata list and one entry with its body. Read-only; signed-in people see
	// every entry (the handlers bypass kb_can_read; agent tools still obey it),
	// and ?project= only narrows — it is never an authorisation.
	mux.HandleFunc("GET /api/kb/entries", viewer(s.listKBEntries))
	mux.HandleFunc("GET /api/kb/entries/{ref}", viewer(s.getKBEntry))
	mux.HandleFunc("POST /api/kb/entries/{ref}/share", admin(s.shareKBEntry))
	mux.HandleFunc("POST /api/kb/entries/{ref}/review", admin(s.reviewKBEntry))
	s.skillRoutes(mux, viewer, operator, admin)
	mux.HandleFunc("GET /api/teams/{id}", viewer(s.getTeam))

	mux.HandleFunc("GET /api/commander", operator(s.getCommander))
	mux.HandleFunc("PUT /api/commander", admin(s.putCommander))
	mux.HandleFunc("GET /api/conversations/current", operator(s.currentConversation))
	mux.HandleFunc("GET /api/conversations", operator(s.listConversations))
	mux.HandleFunc("POST /api/conversations", operator(s.createConversation))
	mux.HandleFunc("GET /api/conversations/{id}", operator(s.getConversation))
	mux.HandleFunc("PUT /api/conversations/{id}", operator(s.updateConversation))
	mux.HandleFunc("DELETE /api/conversations/{id}", operator(s.deleteConversation))
	mux.HandleFunc("GET /api/conversations/{id}/events", operator(s.listConversationEvents))
	mux.HandleFunc("GET /api/conversations/{id}/history", operator(s.conversationHistory))
	mux.HandleFunc("POST /api/conversations/{id}/messages", operator(s.sendMessage))
	mux.HandleFunc("GET /api/conversations/{id}/queue", operator(s.conversationQueue))
	mux.HandleFunc("PUT /api/conversations/{id}/queue", operator(s.setConversationQueue))
	mux.HandleFunc("POST /api/conversations/{id}/attachments", operator(s.uploadAttachment))
	mux.HandleFunc("GET /api/attachments/{id}", operator(s.attachmentRaw))
	// The composer needs the attachment retention to drop drafts the backend already deleted.
	mux.HandleFunc("GET /api/attachments/ttl", operator(s.getAttachmentTTL))
	mux.HandleFunc("DELETE /api/attachments/{id}", operator(s.deleteAttachment))
	mux.HandleFunc("POST /api/conversations/{id}/cancel", operator(s.cancelReply))
	mux.HandleFunc("POST /api/conversations/{id}/approvals/{approval}", operator(s.resolveApproval))

	mux.HandleFunc("POST /api/runs", operator(s.startRun))
	mux.HandleFunc("POST /api/runs/{id}/cancel", operator(s.cancelRun))
	mux.HandleFunc("POST /api/runs/{id}/pause", operator(s.pauseRun))
	mux.HandleFunc("POST /api/teams", operator(s.createTeam))
	mux.HandleFunc("PUT /api/teams/{id}", operator(s.updateTeam))
	mux.HandleFunc("DELETE /api/teams/{id}", operator(s.deleteTeam))

	mux.HandleFunc("GET /api/settings/endpoints", admin(s.listEndpointSettings))
	mux.HandleFunc("POST /api/settings/endpoints", admin(s.createEndpoint))
	mux.HandleFunc("PUT /api/settings/endpoints/{id}", admin(s.updateEndpoint))
	mux.HandleFunc("DELETE /api/settings/endpoints/{id}", admin(s.deleteEndpoint))
	mux.HandleFunc("POST /api/settings/endpoints/{id}/test", admin(s.testEndpoint))
	mux.HandleFunc("GET /api/settings/endpoints/{id}/models", admin(s.listProviderModels))
	mux.HandleFunc("GET /api/settings/remote", admin(s.getRemote))
	mux.HandleFunc("POST /api/settings/remote", admin(s.createRemote))
	mux.HandleFunc("PUT /api/settings/remote/{id}", admin(s.updateRemote))
	mux.HandleFunc("DELETE /api/settings/remote/{id}", admin(s.deleteRemote))
	mux.HandleFunc("POST /api/settings/remote/{id}/scan", admin(s.scanRemote))
	mux.HandleFunc("POST /api/settings/remote/{id}/trust", admin(s.trustRemote))
	mux.HandleFunc("POST /api/settings/remote/{id}/test", admin(s.testRemote))
	mux.HandleFunc("DELETE /api/settings/remote/{id}/grants/{team}", admin(s.revokeRemote))
	mux.HandleFunc("GET /api/settings/plugins", admin(s.getPlugins))
	mux.HandleFunc("POST /api/settings/plugins", admin(s.createPlugin))
	mux.HandleFunc("PUT /api/settings/plugins/{id}", admin(s.updatePlugin))
	mux.HandleFunc("DELETE /api/settings/plugins/{id}", admin(s.deletePlugin))
	mux.HandleFunc("POST /api/settings/plugins/{id}/check", admin(s.checkPlugin))
	mux.HandleFunc("PUT /api/settings/plugins/{id}/tools/{tool}", admin(s.setPluginPolicy))
	mux.HandleFunc("PUT /api/settings/plugins/{id}/grants/{team}", admin(s.grantPlugin))
	mux.HandleFunc("DELETE /api/settings/plugins/{id}/grants/{team}", admin(s.revokePlugin))
	mux.HandleFunc("GET /api/approvals", viewer(s.listRunApprovals))
	mux.HandleFunc("POST /api/runs/{id}/approvals/{approval}", operator(s.resolveRunApproval))
	mux.HandleFunc("GET /api/settings/prompts", admin(s.listPrompts))
	mux.HandleFunc("PUT /api/settings/prompts/{role}", admin(s.savePrompt))
	mux.HandleFunc("POST /api/settings/prompts/{role}/preview", admin(s.previewPrompt))
	mux.HandleFunc("GET /api/settings/prompts/{role}/versions", admin(s.promptVersions))
	mux.HandleFunc("GET /api/settings/tools", admin(s.getTools))
	mux.HandleFunc("PUT /api/settings/tools", admin(s.putToolSettings))
	mux.HandleFunc("GET /api/settings/limits", admin(s.getRunLimits))
	mux.HandleFunc("PUT /api/settings/limits", admin(s.putRunLimits))
	mux.HandleFunc("GET /api/settings/tools/stats", admin(s.toolStats))
	mux.HandleFunc("POST /api/settings/search-backends", admin(s.createSearchBackend))
	mux.HandleFunc("PUT /api/settings/search-backends/{id}", admin(s.updateSearchBackend))
	mux.HandleFunc("DELETE /api/settings/search-backends/{id}", admin(s.deleteSearchBackend))
	mux.HandleFunc("POST /api/settings/search-backends/{id}/test", admin(s.testSearchBackend))
	mux.HandleFunc("GET /api/prompt-layers", operator(s.getPromptLayer))
	mux.HandleFunc("PUT /api/prompt-layers", operator(s.putPromptLayer))
	mux.HandleFunc("GET /api/prompt-layers/versions", operator(s.promptLayerVersions))
	mux.HandleFunc("GET /api/settings/vault", admin(s.getVaultSettings))
	mux.HandleFunc("PUT /api/settings/vault/chains", admin(s.putVaultChains))
	mux.HandleFunc("PUT /api/settings/vault/rules", admin(s.putVaultRules))
	mux.HandleFunc("POST /api/settings/vault/test-chain", admin(s.testVaultChain))
	mux.HandleFunc("GET /api/vault/wallets", admin(s.listWallets))
	mux.HandleFunc("POST /api/vault/wallets", admin(s.createWallet))
	mux.HandleFunc("GET /api/vault/wallets/{id}", admin(s.getWallet))
	mux.HandleFunc("PUT /api/vault/wallets/{id}", admin(s.updateWallet))
	mux.HandleFunc("GET /api/vault/wallets/{id}/balances", admin(s.walletBalances))
	mux.HandleFunc("POST /api/vault/wallets/{id}/export", admin(s.exportWalletKey))
	mux.HandleFunc("POST /api/vault/wallets/{id}/transfer", admin(s.walletTransfer))
	mux.HandleFunc("GET /api/vault/txs", admin(s.listWalletTxs))
	mux.HandleFunc("GET /api/vault/pending", admin(s.vaultPending))
	mux.HandleFunc("POST /api/vault/txs/{id}/approve", admin(s.decideWalletTx(true)))
	mux.HandleFunc("POST /api/vault/txs/{id}/reject", admin(s.decideWalletTx(false)))
	mux.HandleFunc("GET /api/users", admin(s.listUsers))
	mux.HandleFunc("POST /api/users", admin(s.createUser))
	mux.HandleFunc("PUT /api/users/{id}", admin(s.updateUser))
	mux.HandleFunc("DELETE /api/users/{id}", admin(s.deleteUser))
	return s.logRequests(mux)
}

// csrf rejects state-changing requests that do not carry the custom header
// our UI sends. Browsers cannot attach it cross-site without a CORS
// preflight, which this server never approves.
func (s *Server) csrf(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Requested-With") != "fetch" {
			writeErr(w, http.StatusForbidden, "missing X-Requested-With header")
			return
		}
		next(w, r)
	}
}

func (s *Server) require(need auth.Role, h handler) http.HandlerFunc {
	return s.csrf(func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.currentUser(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "Please sign in first")
			return
		}
		if !auth.Allows(u.Role, need) {
			writeErr(w, http.StatusForbidden, "This account is not allowed to do this")
			return
		}
		h(w, r, u)
	})
}

func (s *Server) currentUser(r *http.Request) (auth.User, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return auth.User{}, false
	}
	u, err := s.Store.SessionUser(r.Context(), auth.HashToken(c.Value))
	if err != nil {
		return auth.User{}, false
	}
	return u, true
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if r.URL.Path != "/api/health" {
			s.Log.Debug("http", "method", r.Method, "path", r.URL.Path, "ms", time.Since(start).Milliseconds())
		}
	})
}

func clientIP(r *http.Request) string {
	// The server is only reachable through the reverse proxy, which sets
	// X-Forwarded-For.
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.Ping(r.Context()); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---- runs ----

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request, _ auth.User) {
	project, ok := s.projectFilter(w, r)
	if !ok {
		return
	}
	runs, err := s.Store.ListRuns(r.Context(), project, 100)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) startRun(w http.ResponseWriter, r *http.Request, u auth.User) {
	var req StartRunRequest
	if !decodeBody(w, r, &req) {
		return
	}
	project, ok := s.projectFor(w, r, req.ProjectID)
	if !ok {
		return
	}
	sr := orchestrator.StartRequest{Prompt: req.Prompt, Label: req.Title, Endpoint: req.Endpoint, Model: req.Model, UserID: u.ID, ProjectID: project,
		Acceptance: req.Acceptance, BudgetMinutes: req.BudgetMinutes, NoteFields: req.NoteFields}
	if req.TeamID != "" {
		team, err := s.Store.GetTeam(r.Context(), req.TeamID)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusBadRequest, "Team not found")
			return
		}
		if err != nil {
			s.internal(w, err)
			return
		}
		sr.Team = &team
	}
	run, err := s.Runner.Start(r.Context(), sr)
	if errors.Is(err, orchestrator.ErrBadRequest) {
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), orchestrator.ErrBadRequest.Error()+": "))
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	if run.Label == "" && s.Chats != nil {
		s.Chats.LabelMissionsSoon()
	}
	writeJSON(w, http.StatusCreated, run)
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id := r.PathValue("id")
	run, err := s.Store.GetRun(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "run not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	d := RunDetail{Run: run}
	if d.Sources, err = s.Store.ListRunSources(r.Context(), id); err == nil {
		if d.Notes, err = s.Store.ListRunNotes(r.Context(), id); err == nil {
			d.Milestones, err = s.Store.ListRunMilestones(r.Context(), id)
		}
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if _, err := s.Store.GetRun(r.Context(), r.PathValue("id")); err != nil {
		writeErr(w, http.StatusNotFound, "run not found")
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	evs, err := s.Store.ListRunEvents(r.Context(), r.PathValue("id"), after, 5000)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, evs)
}

// resumeRun reopens a finished team run so the team carries on.
func (s *Server) resumeRun(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in ResumeRunRequest
	if r.ContentLength > 0 && !decodeBody(w, r, &in) {
		return
	}
	run, err := s.Runner.Resume(r.Context(), orchestrator.ResumeRequest{RunID: r.PathValue("id"), Note: in.Note, By: u.Username, UserID: u.ID})
	switch {
	case errors.Is(err, orchestrator.ErrNotFound):
		writeErr(w, http.StatusNotFound, "run not found")
	case errors.Is(err, orchestrator.ErrBadRequest):
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), orchestrator.ErrBadRequest.Error()+": "))
	case err != nil:
		s.internal(w, err)
	default:
		writeJSON(w, http.StatusAccepted, run)
	}
}

// replaceMember gives a member's seat in a team run to another model.
func (s *Server) replaceMember(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in ReplaceMemberRequest
	if !decodeBody(w, r, &in) {
		return
	}
	res, err := s.Runner.Replace(r.Context(), orchestrator.ReplaceRequest{RunID: r.PathValue("id"), Member: in.Member, Endpoint: in.Endpoint,
		Model: in.Model, Reason: in.Reason, Note: in.Note, AlsoTeam: in.AlsoTeam, By: u.Username, UserID: u.ID})
	switch {
	case errors.Is(err, orchestrator.ErrNotFound):
		writeErr(w, http.StatusNotFound, "run not found")
	case errors.Is(err, orchestrator.ErrBadRequest):
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), orchestrator.ErrBadRequest.Error()+": "))
	case err != nil:
		s.internal(w, err)
	default:
		writeJSON(w, http.StatusAccepted, ReplaceMemberResult{Member: res.Member, From: res.From, To: res.To, Live: res.Live, TeamUpdated: res.TeamUpdated})
	}
}

// pauseRun stops a running run but keeps it resumable: the reason is
// required, recorded on the run, and shown until the run carries on.
func (s *Server) pauseRun(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in PauseRunRequest
	if !decodeBody(w, r, &in) {
		return
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		writeErr(w, http.StatusBadRequest, "A reason for pausing is required")
		return
	}
	id := r.PathValue("id")
	run, err := s.Store.GetRun(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "run not found")
		return
	}
	// An audit run cannot be resumed, so it cannot be paused either.
	if run.Kind != core.RunSolo && run.Kind != core.RunTeam {
		writeErr(w, http.StatusBadRequest, "Only solo and team runs can be paused")
		return
	}
	if !s.Runner.Pause(id, reason) {
		writeErr(w, http.StatusConflict, "run is not active")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"paused": true})
}

func (s *Server) cancelRun(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if !s.Runner.Cancel(r.PathValue("id")) {
		writeErr(w, http.StatusConflict, "run is not active")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"cancelled": true})
}

// websocket streams a run's events: persisted backlog after ?after=, then
// live events (including ephemeral llm.delta). Subscribing before reading
// the backlog guarantees no gap; duplicates are skipped by ID.
func (s *Server) websocket(w http.ResponseWriter, r *http.Request, u auth.User) {
	scope := r.URL.Query().Get("run")
	var tailFrom int64 // a conversation opened at its tail
	var tailMore bool
	list := func(ctx context.Context, after int64) ([]core.Event, error) {
		return s.Store.ListRunEvents(ctx, scope, after, 1000)
	}
	if conv := r.URL.Query().Get("conversation"); conv != "" {
		c, _, err := s.Store.GetConversation(r.Context(), conv)
		if err != nil || (c.CreatedBy != u.ID && u.Role != auth.RoleAdmin) {
			writeErr(w, http.StatusNotFound, "conversation not found")
			return
		}
		if !auth.Allows(u.Role, auth.RoleOperator) {
			writeErr(w, http.StatusForbidden, "This account is not allowed to do this")
			return
		}
		scope = conv
		list = func(ctx context.Context, after int64) ([]core.Event, error) {
			return s.Store.ListConversationEvents(ctx, scope, after, 1000)
		}
		// ?tail=n on a first connect: only the last n exchanges; the page
		// fetches older ones as the user scrolls up.
		if n, _ := strconv.Atoi(r.URL.Query().Get("tail")); n > 0 && r.URL.Query().Get("after") == "0" {
			start, more, err := s.Store.ConversationExchangeStart(r.Context(), conv, 0, min(n, maxExchangesPage))
			if err != nil {
				s.internal(w, err)
				return
			}
			if more {
				tailFrom, tailMore = start, true
			}
		}
	} else if _, err := s.Store.GetRun(r.Context(), scope); err != nil {
		writeErr(w, http.StatusNotFound, "run not found")
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if tailFrom > 0 {
		after = tailFrom - 1
	}

	// Accept verifies Origin matches Host, blocking cross-site sockets.
	// Compression: histories are text and shrink several times, which
	// matters on a slow link.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionContextTakeover})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(r.Context())

	sub := s.Bus.Subscribe(scope)
	defer sub.Close()

	lastID := after
	for {
		backlog, err := list(ctx, lastID)
		if err != nil {
			conn.Close(websocket.StatusInternalError, "backlog failed")
			return
		}
		for i := range backlog {
			if err := s.send(ctx, conn, WSMessage{Kind: "event", Event: &backlog[i]}); err != nil {
				return
			}
			lastID = backlog[i].ID
		}
		if len(backlog) < 1000 {
			break
		}
	}
	// Tell the client the history is complete, so it can tell an empty
	// conversation from one whose events have not arrived yet.
	if err := s.send(ctx, conn, WSMessage{Kind: "synced", LastID: lastID, FirstID: tailFrom, More: tailMore}); err != nil {
		return
	}

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		case ev, ok := <-sub.C:
			if !ok { // dropped as a slow consumer: ask the client to resync
				_ = s.send(ctx, conn, WSMessage{Kind: "resync", LastID: lastID})
				conn.Close(websocket.StatusTryAgainLater, "resync")
				return
			}
			if ev.ID != 0 && ev.ID <= lastID {
				continue
			}
			if err := s.send(ctx, conn, WSMessage{Kind: "event", Event: &ev}); err != nil {
				return
			}
			if ev.ID != 0 {
				lastID = ev.ID
			}
		}
	}
}

func (s *Server) send(ctx context.Context, conn *websocket.Conn, m WSMessage) error {
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return wsjson.Write(wctx, conn, m)
}

// ---- helpers ----

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func (s *Server) internal(w http.ResponseWriter, err error) {
	s.Log.Error("internal error", "err", err)
	writeErr(w, http.StatusInternalServerError, "internal error")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, ErrorResponse{Error: msg})
}
