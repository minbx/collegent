package api

// The web knowledge base is a human page: signed in is enough, anonymous is not.

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/minbx/collegent/internal/auth"
)

// principalForUser is the only place the page handlers get their principal from;
// it must ask the store to skip kb_can_read's scope predicate, or a viewer in no
// team would see an empty list even though the page is meant to show everything.
func TestPrincipalForUserBypassesKBScope(t *testing.T) {
	p := principalForUser(auth.User{ID: "00000000-0000-0000-0000-000000000002", Role: auth.RoleViewer})
	if !p.BypassKBScope {
		t.Fatalf("web principal must bypass the KB scope filter, got %+v", p)
	}
	if p.IsAdmin {
		t.Fatalf("a viewer must not become an admin: %+v", p)
	}
}

// ...but the routes still require a session. No cookie -> 401, and the handler
// never runs (this zero Server has no Store, so touching it would panic).
func TestKBEntriesRejectAnonymous(t *testing.T) {
	s := &Server{Log: slog.Default()}
	h := s.Handler()
	for _, path := range []string{
		"/api/kb/entries",
		"/api/kb/entries/kb_00000000000000000000000000000000",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: anonymous status = %d, want 401", path, rec.Code)
		}
	}
}
