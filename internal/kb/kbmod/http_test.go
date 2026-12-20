package kbmod

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/module/moduletest"
	"github.com/minbx/collegent/internal/store"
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

// guardHTTP refuses every request, saying which guard did.
type guardHTTP struct{ moduletest.HTTP }

func refuse(guard string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { module.WriteErr(w, http.StatusUnauthorized, guard) }
}
func (guardHTTP) Viewer(module.Handler) http.HandlerFunc   { return refuse("viewer") }
func (guardHTTP) Operator(module.Handler) http.HandlerFunc { return refuse("operator") }
func (guardHTTP) Admin(module.Handler) http.HandlerFunc    { return refuse("admin") }

// The web knowledge base is a human page: signed in is enough to read it,
// sharing and reviewing are an administrator's.
func TestRoutesAreGuarded(t *testing.T) {
	mux := http.NewServeMux()
	New(nil, nil).Routes(mux, guardHTTP{})
	for _, c := range []struct{ method, path, guard string }{
		{"GET", "/api/kb/search?q=x", "viewer"},
		{"GET", "/api/kb/topics", "viewer"},
		{"GET", "/api/kb/entries", "viewer"},
		{"GET", "/api/kb/entries/kb_00000000000000000000000000000000", "viewer"},
		{"POST", "/api/kb/entries/kb_00000000000000000000000000000000/share", "admin"},
		{"POST", "/api/kb/entries/kb_00000000000000000000000000000000/review", "admin"},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(c.method, c.path, nil))
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), `"`+c.guard+`"`) {
			t.Errorf("%s %s: %d %s, want the %s guard", c.method, c.path, w.Code, w.Body, c.guard)
		}
	}
}

// pageStore serves the library page.
type pageStore struct {
	Store
	shared []string
}

func (p *pageStore) SetKBShared(_ context.Context, ref, _ string, share bool) (store.KBRecord, error) {
	if ref == "kb_"+strings.Repeat("0", 32) {
		return store.KBRecord{}, store.ErrNotFound
	}
	p.shared = append(p.shared, ref)
	return store.KBRecord{Ref: ref}, nil
}

func TestPageRoutes(t *testing.T) {
	st := &pageStore{}
	mux := http.NewServeMux()
	New(st, nil).Routes(mux, moduletest.HTTP{})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	if w := do("GET", "/api/kb/search", ""); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("an empty search: %d %s", w.Code, w.Body)
	}
	if w := do("GET", "/api/kb/topics", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "CWE-") {
		t.Fatalf("topics: %d", w.Code)
	}
	if w := do("GET", "/api/kb/entries?project=nope", ""); w.Code != 400 {
		t.Fatalf("a project that is no uuid: %d", w.Code)
	}
	if w := do("GET", "/api/kb/entries/note:x", ""); w.Code != 400 {
		t.Fatalf("a ref that is no kb_ ref: %d", w.Code)
	}
	ref := "kb_" + strings.Repeat("a", 32)
	if w := do("POST", "/api/kb/entries/"+ref+"/share", `{"shared":true}`); w.Code != 200 || len(st.shared) != 1 {
		t.Fatalf("share: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/kb/entries/kb_"+strings.Repeat("0", 32)+"/share", `{"shared":true}`); w.Code != 404 {
		t.Fatalf("share unknown: %d", w.Code)
	}
}

func TestParseKBArchived(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", true}, // no parameter: the default (active shelf)
		{"active", "active", true},
		{"only", "only", true},  // archived only
		{"all", "all", true},    // both
		{" All ", "all", true},  // trimmed
		{"archived", "", false}, // not a name this endpoint knows
		{"ONLY", "only", true},  // case-insensitive, like the store
		{"1", "", false},
	}
	for _, c := range cases {
		got, ok := parseKBArchived(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("parseKBArchived(%q) = (%q, %v), want (%q, %v)", c.in, got, ok, c.want, c.ok)
			continue
		}
		t.Logf("ok: parseKBArchived(%q) = (%q, %v)", c.in, got, ok)
	}
}
