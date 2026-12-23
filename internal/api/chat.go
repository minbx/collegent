package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/orchestrator"
	"github.com/minbx/collegent/internal/store"
)

// conversation loads a conversation the user may access (owner or admin).
func (s *Server) conversation(w http.ResponseWriter, r *http.Request, u auth.User) (core.Conversation, bool) {
	c, _, err := s.Store.GetConversation(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && c.CreatedBy != u.ID && u.Role != auth.RoleAdmin) {
		writeErr(w, http.StatusNotFound, "Conversation not found")
		return core.Conversation{}, false
	}
	if err != nil {
		s.internal(w, err)
		return core.Conversation{}, false
	}
	return c, true
}

func (s *Server) listConversations(w http.ResponseWriter, r *http.Request, u auth.User) {
	filter, ok := s.projectFilter(w, r)
	if !ok {
		return
	}
	cs, err := s.Store.ListConversations(r.Context(), u.ID, filter)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cs)
}

// commanderModel returns the configured Commander model.
func (s *Server) commanderModel(ctx context.Context) (core.CommanderModel, error) {
	var cm core.CommanderModel
	err := s.Store.GetSetting(ctx, "commander", &cm)
	return cm, err
}

func (s *Server) getCommander(w http.ResponseWriter, r *http.Request, _ auth.User) {
	cm, err := s.commanderModel(r.Context())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.internal(w, err)
		return
	}
	st := CommanderStatus{Endpoint: cm.Endpoint, Model: cm.Model, Configured: err == nil}
	if ep, ok := s.Endpoints.Get(cm.Endpoint); ok {
		st.EndpointName, st.Available = ep.Name, ep.Available()
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) putCommander(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req core.CommanderModel
	if !decodeBody(w, r, &req) {
		return
	}
	req.Model = strings.TrimSpace(req.Model)
	ep, ok := s.Endpoints.Get(req.Endpoint)
	switch {
	case !ok:
		writeErr(w, http.StatusBadRequest, "Model endpoint not found")
		return
	case !ep.Available():
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("%q has no API key yet", ep.Name))
		return
	case req.Model == "":
		writeErr(w, http.StatusBadRequest, "Choose a model")
		return
	}
	if err := s.Store.PutSetting(r.Context(), "commander", req); err != nil {
		s.internal(w, err)
		return
	}
	s.getCommander(w, r, auth.User{})
}

func (s *Server) newConversation(r *http.Request, u auth.User, project, title string) (core.Conversation, error) {
	cm, _ := s.commanderModel(r.Context()) // may be unset; Send reports that
	return s.Store.CreateConversation(r.Context(), project, strings.TrimSpace(title), u.ID, cm.Endpoint, cm.Model)
}

func (s *Server) createConversation(w http.ResponseWriter, r *http.Request, u auth.User) {
	var req ConversationInput
	if !decodeBody(w, r, &req) {
		return
	}
	title := ""
	if req.Title != nil {
		title = *req.Title
	}
	project, ok := s.projectFor(w, r, req.ProjectID)
	if !ok {
		return
	}
	c, err := s.newConversation(r, u, project, title)
	if err != nil {
		s.internal(w, err)
		return
	}
	if c.Title != "" {
		if err := s.Store.SetConversationTitle(r.Context(), c.ID, c.Title, core.TitleUser, 0); err != nil {
			s.internal(w, err)
			return
		}
		c.TitleSource = core.TitleUser
	}
	writeJSON(w, http.StatusCreated, c)
}

// currentConversation returns the user's most recent conversation, starting
// one if there is none, so the chat page opens ready to talk.
func (s *Server) currentConversation(w http.ResponseWriter, r *http.Request, u auth.User) {
	filter, ok := s.projectFilter(w, r)
	if !ok {
		return
	}
	cs, err := s.Store.ListConversations(r.Context(), u.ID, filter)
	if err != nil {
		s.internal(w, err)
		return
	}
	if len(cs) > 0 {
		writeJSON(w, http.StatusOK, cs[0])
		return
	}
	project, ok := s.projectFor(w, r, filter)
	if !ok {
		return
	}
	c, err := s.newConversation(r, u, project, "")
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) getConversation(w http.ResponseWriter, r *http.Request, u auth.User) {
	if c, ok := s.conversation(w, r, u); ok {
		writeJSON(w, http.StatusOK, c)
	}
}

func (s *Server) updateConversation(w http.ResponseWriter, r *http.Request, u auth.User) {
	c, ok := s.conversation(w, r, u)
	if !ok {
		return
	}
	var req ConversationInput
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Endpoint != "" || req.Model != "" {
		model := strings.TrimSpace(req.Model)
		ep, ok := s.Endpoints.Get(req.Endpoint)
		switch {
		case !ok:
			writeErr(w, http.StatusBadRequest, "Model endpoint not found")
			return
		case !ep.Available():
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("%q has no API key yet", ep.Name))
			return
		case model == "":
			writeErr(w, http.StatusBadRequest, "Choose a model")
			return
		case s.Chats.Busy(c.ID):
			writeErr(w, http.StatusConflict, "The main agent is replying; change the model after it finishes")
			return
		}
		updated, err := s.Store.UpdateConversationMeta(r.Context(), c.ID, c.Title, ep.ID, model)
		if err != nil {
			s.internal(w, err)
			return
		}
		c = updated
		// "none" means nothing to Anthropic, "xhigh" may: a level the new
		// model's protocol does not take goes back to the model's setting.
		if req.Effort == nil && !config.ValidEffort(ep.ProtocolOf(model), c.Effort) {
			clear := ""
			req.Effort = &clear
		}
	}
	if req.Effort != nil {
		effort := strings.TrimSpace(*req.Effort)
		// Changing it mid-reply is fine: the reply in progress keeps its
		// level, the next message picks up the new one.
		if ep, ok := s.Endpoints.Get(c.Endpoint); ok && !config.ValidEffort(ep.ProtocolOf(c.Model), effort) {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("This model does not support thinking effort %q", effort))
			return
		}
		updated, err := s.Store.SetConversationEffort(r.Context(), c.ID, effort)
		if err != nil {
			s.internal(w, err)
			return
		}
		c = updated
	}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if r := []rune(title); len(r) > 80 {
			title = string(r[:80])
		}
		// A title typed by hand is kept; clearing it hands naming back to
		// the model.
		source := core.TitleUser
		if title == "" {
			source = core.TitleNone
		}
		if err := s.Store.SetConversationTitle(r.Context(), c.ID, title, source, 0); err != nil {
			s.internal(w, err)
			return
		}
		if title == "" && !s.Chats.Busy(c.ID) {
			s.Chats.RetitleSoon(c.ID, true)
		}
		c.Title, c.TitleSource = title, source
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) deleteConversation(w http.ResponseWriter, r *http.Request, u auth.User) {
	c, ok := s.conversation(w, r, u)
	if !ok {
		return
	}
	s.Chats.Forget(c.ID)
	if err := s.Store.DeleteConversation(r.Context(), c.ID); err != nil {
		s.internal(w, err)
		return
	}
	s.purge(r.Context(), c.ID)
	w.WriteHeader(http.StatusNoContent)
}

// purge removes the files of deleted runs and conversations. One that cannot
// be removed is logged, not reported: they are deleted either way, and the
// files are unreachable without them.
func (s *Server) purge(ctx context.Context, ids ...string) {
	if s.Sandbox == nil {
		return
	}
	for _, id := range ids {
		if err := s.Sandbox.Purge(ctx, id); err != nil {
			s.Log.Warn("deleted, files left behind", "id", id, "err", err)
		}
	}
}

func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request, u auth.User) {
	c, ok := s.conversation(w, r, u)
	if !ok {
		return
	}
	var req SendMessageRequest
	if !decodeBody(w, r, &req) {
		return
	}
	err := s.Chats.Send(r.Context(), c.ID, u.ID, u.Username, req.Text, req.Attachments...)
	switch {
	case errors.Is(err, orchestrator.ErrBusy):
		writeErr(w, http.StatusConflict, "The main agent is still replying to the previous message")
	case errors.Is(err, orchestrator.ErrNoCommanderModel):
		writeErr(w, http.StatusConflict, "No model is set for the main agent yet; an administrator can set it at the top of the chat page")
	case errors.Is(err, orchestrator.ErrBadRequest):
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), orchestrator.ErrBadRequest.Error()+": "))
	case err != nil:
		s.internal(w, err)
	default:
		writeJSON(w, http.StatusAccepted, map[string]bool{"accepted": true})
	}
}

// conversationQueue lists the messages waiting for the Commander to finish.
func (s *Server) conversationQueue(w http.ResponseWriter, r *http.Request, u auth.User) {
	c, ok := s.conversation(w, r, u)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, QueuedMessages{Items: queuedDTO(s.Chats.Queue(c.ID))})
}

// setConversationQueue reorders, edits and removes waiting messages.
func (s *Server) setConversationQueue(w http.ResponseWriter, r *http.Request, u auth.User) {
	c, ok := s.conversation(w, r, u)
	if !ok {
		return
	}
	var req SetQueueRequest
	if !decodeBody(w, r, &req) {
		return
	}
	items := make([]orchestrator.Queued, 0, len(req.Items))
	for _, it := range req.Items {
		items = append(items, orchestrator.Queued{ID: it.ID, Text: it.Text})
	}
	writeJSON(w, http.StatusOK, QueuedMessages{Items: queuedDTO(s.Chats.SetQueue(c.ID, items))})
}

func queuedDTO(in []orchestrator.Queued) []QueuedMessage {
	out := make([]QueuedMessage, 0, len(in))
	for _, q := range in {
		out = append(out, QueuedMessage{ID: q.ID, Text: q.Text, By: q.By, Notice: q.Notice})
	}
	return out
}

func (s *Server) cancelReply(w http.ResponseWriter, r *http.Request, u auth.User) {
	c, ok := s.conversation(w, r, u)
	if !ok {
		return
	}
	if !s.Chats.Cancel(c.ID) {
		writeErr(w, http.StatusConflict, "No reply is in progress")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"cancelled": true})
}

func (s *Server) resolveApproval(w http.ResponseWriter, r *http.Request, u auth.User) {
	c, ok := s.conversation(w, r, u)
	if !ok {
		return
	}
	var req ApprovalDecision
	if !decodeBody(w, r, &req) {
		return
	}
	if err := s.Chats.Resolve(c.ID, r.PathValue("approval"), req.Approve, req.Comment, u.Username); err != nil {
		writeErr(w, http.StatusConflict, "This proposal has already been handled or has expired")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// maxExchangesPage caps how many exchanges one history page holds.
const maxExchangesPage = 50

// conversationHistory returns the n exchanges before ?before= (an event ID
// the page already has), for scrolling back through a long conversation.
func (s *Server) conversationHistory(w http.ResponseWriter, r *http.Request, u auth.User) {
	c, ok := s.conversation(w, r, u)
	if !ok {
		return
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	n, _ := strconv.Atoi(r.URL.Query().Get("exchanges"))
	if before <= 0 {
		writeErr(w, http.StatusBadRequest, "before is required")
		return
	}
	n = min(max(n, 1), maxExchangesPage)
	start, more, err := s.Store.ConversationExchangeStart(r.Context(), c.ID, before, n)
	if err != nil {
		s.internal(w, err)
		return
	}
	evs, err := s.Store.ListConversationEventsRange(r.Context(), c.ID, start, before)
	if err != nil {
		s.internal(w, err)
		return
	}
	if evs == nil {
		evs = []core.Event{}
	}
	writeJSON(w, http.StatusOK, ConversationHistory{Events: evs, FirstID: start, More: more})
}

func (s *Server) listConversationEvents(w http.ResponseWriter, r *http.Request, u auth.User) {
	c, ok := s.conversation(w, r, u)
	if !ok {
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	evs, err := s.Store.ListConversationEvents(r.Context(), c.ID, after, 5000)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, evs)
}
