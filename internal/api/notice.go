package api

import (
	"net/http"

	"github.com/minbx/collegent/internal/auth"
)

const startupNoticeLimit = 20

// listStartupNotices returns the platform-level "server is up" notices,
// newest first. They do not belong to a run or a conversation, so they live
// outside the event log: one row per successful server start.
func (s *Server) listStartupNotices(w http.ResponseWriter, r *http.Request, _ auth.User) {
	notices, err := s.Store.ListStartupNotices(r.Context(), startupNoticeLimit)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, notices)
}
