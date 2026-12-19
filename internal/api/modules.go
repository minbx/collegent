package api

import (
	"context"
	"net/http"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/module"
)

// moduleHTTP lends a module the server's guards and shared checks for its
// routes (module.RouteProvider).
type moduleHTTP struct{ s *Server }

func (h moduleHTTP) Viewer(f module.Handler) http.HandlerFunc {
	return h.s.require(auth.RoleViewer, handler(f))
}

func (h moduleHTTP) Operator(f module.Handler) http.HandlerFunc {
	return h.s.require(auth.RoleOperator, handler(f))
}

func (h moduleHTTP) Admin(f module.Handler) http.HandlerFunc {
	return h.s.require(auth.RoleAdmin, handler(f))
}

func (h moduleHTTP) Internal(w http.ResponseWriter, err error) { h.s.internal(w, err) }

func (h moduleHTTP) ProjectFilter(w http.ResponseWriter, r *http.Request) (string, bool) {
	return h.s.projectFilter(w, r)
}

func (h moduleHTTP) ProjectFor(w http.ResponseWriter, r *http.Request, id string) (string, bool) {
	return h.s.projectFor(w, r, id)
}

func (h moduleHTTP) ConfirmPassword(ctx context.Context, u auth.User, password string) (bool, error) {
	rec, err := h.s.Store.GetUserByUsername(ctx, u.Username)
	if err != nil {
		return false, err
	}
	return auth.CheckPassword(rec.PasswordHash, password), nil
}

// moduleRoutes registers every module's routes beside the server's own.
func (s *Server) moduleRoutes(mux *http.ServeMux) {
	for _, p := range module.Each[module.RouteProvider](s.Modules) {
		p.Routes(mux, moduleHTTP{s})
	}
}
