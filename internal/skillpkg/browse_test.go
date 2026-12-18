package skillpkg

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/git/trees/HEAD":
			json.NewEncoder(w).Encode(map[string]any{"tree": []map[string]string{ //nolint:errcheck
				{"path": "README.md", "type": "blob"},
				{"path": "skills", "type": "tree"},
				{"path": "skills/design/SKILL.md", "type": "blob"},
				{"path": "skills/design/LICENSE.txt", "type": "blob"},
				{"path": "skills/broken/SKILL.md", "type": "blob"},
				{"path": "other/x/SKILL.md", "type": "blob"},
			}})
		case "/raw/o/r/HEAD/skills/design/SKILL.md":
			w.Write([]byte(goodMD)) //nolint:errcheck
		case "/raw/o/r/HEAD/skills/broken/SKILL.md":
			w.Write([]byte("# no frontmatter")) //nolint:errcheck
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	g := &GitHub{Client: srv.Client(), APIBase: srv.URL, RawHosts: []string{strings.TrimPrefix(srv.URL, "http://")}}
	ls, err := g.Browse(context.Background(), Location{Owner: "o", Repo: "r", Path: "skills"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ls) != 2 || ls[0].Path != "skills/broken" || ls[0].Problem == "" || ls[1].Name != "frontend-design" ||
		ls[1].URL != "https://github.com/o/r/tree/HEAD/skills/design" {
		t.Fatalf("%+v", ls)
	}
	all, err := g.Browse(context.Background(), Location{Owner: "o", Repo: "r"})
	if err != nil || len(all) != 3 {
		t.Fatalf("whole repo: %+v %v", all, err)
	}
	if _, err := g.Browse(context.Background(), Location{Owner: "o", Repo: "nope"}); err == nil {
		t.Fatal("missing repo")
	}
}
