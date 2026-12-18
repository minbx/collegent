package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/cost"
)

// costReport: GET /api/cost?project=&days=30&tz=-480 (tz: the browser's
// getTimezoneOffset, for daily totals in local days).
func (s *Server) costReport(w http.ResponseWriter, r *http.Request, _ auth.User) {
	project, ok := s.projectFilter(w, r)
	if !ok {
		return
	}
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil || days < 0 || days > 3650 {
		days = 30
	}
	since := time.Time{}
	if days > 0 {
		since = time.Now().AddDate(0, 0, -days)
	}
	loc := time.UTC
	if tz, err := strconv.Atoi(r.URL.Query().Get("tz")); err == nil && tz >= -14*60 && tz <= 14*60 {
		loc = time.FixedZone("", -tz*60)
	}
	ctx := r.Context()
	calls, err := s.Store.CostCalls(ctx, since, project)
	if err != nil {
		s.internal(w, err)
		return
	}
	tools, err := s.Store.CostTools(ctx, since, project)
	if err != nil {
		s.internal(w, err)
		return
	}
	ou, oc, on, err := s.Store.CostOverhead(ctx, since, project)
	if err != nil {
		s.internal(w, err)
		return
	}
	dups, err := s.Store.CostDuplicateFetches(ctx, since, project)
	if err != nil {
		s.internal(w, err)
		return
	}
	projects, err := s.Store.ListProjects(ctx)
	if err != nil {
		s.internal(w, err)
		return
	}
	names := map[string]string{}
	for _, p := range projects {
		names[p.ID] = p.Name
	}
	var backends []core.SearchBackend
	if s.Tools != nil {
		backends = s.Tools.Backends()
	}
	rep := cost.Build(cost.Inputs{
		Since: since, Days: days, Calls: calls, Tools: tools, Overhead: ou, OverheadCost: oc, OverheadN: on, Duplicates: dups,
		Endpoint: func(id string) (config.Endpoint, bool) { return s.Endpoints.Get(id) },
		Backends: backends, ProjectName: func(id string) string { return names[id] }, Location: loc,
	})
	writeJSON(w, http.StatusOK, rep)
}
