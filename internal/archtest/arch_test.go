// Package archtest checks the shape of the code rather than its behaviour:
// every HTTP route with the guard in front of it, and which packages may
// import which. Both are read from the source, so they hold wherever a route
// or an import ends up when code moves between packages.
package archtest

import (
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/minbx/collegent/"

var updateRoutes = flag.Bool("update-routes", false, "rewrite testdata/routes.txt from the current code")

// pkg is one Go package of the repository: its path relative to the module
// and the files that make it (tests excluded).
type pkg struct {
	rel   string
	files []*ast.File
}

func load(t *testing.T) (*token.FileSet, []pkg) {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	byDir := map[string]*pkg{}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "web", ".git", ".claude", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		full, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, filepath.Dir(p))
		if byDir[rel] == nil {
			byDir[rel] = &pkg{rel: filepath.ToSlash(rel)}
		}
		byDir[rel].files = append(byDir[rel].files, full)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var out []pkg
	for _, p := range byDir {
		out = append(out, *p)
	}
	slices.SortFunc(out, func(a, b pkg) int { return strings.Compare(a.rel, b.rel) })
	return fset, out
}

// guards names the wrappers around a handler, outermost first:
// operator(s.csrf(s.x)) → "operator csrf"; a bare s.health → "public".
func guards(e ast.Expr) string {
	var names []string
	for {
		c, ok := e.(*ast.CallExpr)
		if !ok || len(c.Args) == 0 {
			break
		}
		switch f := c.Fun.(type) {
		case *ast.Ident:
			names = append(names, lowerFirst(f.Name))
		case *ast.SelectorExpr:
			// A module's routes use h.Admin(...) where the API uses admin(...).
			names = append(names, lowerFirst(f.Sel.Name))
		default:
			names = append(names, "?")
		}
		e = c.Args[len(c.Args)-1]
	}
	if len(names) == 0 {
		return "public"
	}
	return strings.Join(names, " ")
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// TestRoutes keeps the list of HTTP routes and their guards. A route that
// disappears, appears or changes its guard fails until testdata/routes.txt
// is regenerated with -update-routes and the diff reviewed.
func TestRoutes(t *testing.T) {
	_, pkgs := load(t)
	var lines []string
	for _, p := range pkgs {
		var own []string
		for _, f := range p.files {
			ast.Inspect(f, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok || len(c.Args) != 2 {
					return true
				}
				sel, ok := c.Fun.(*ast.SelectorExpr)
				if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") {
					return true
				}
				lit, ok := c.Args[0].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				pattern, _ := strconv.Unquote(lit.Value)
				own = append(own, pattern+"\t"+guards(c.Args[1]))
				return true
			})
		}
		slices.Sort(own)
		if d := duplicates(own); d != "" {
			t.Errorf("%s registers a route twice: %s", p.rel, d)
		}
		lines = append(lines, own...)
	}
	slices.Sort(lines)
	got := strings.Join(lines, "\n") + "\n"
	path := filepath.Join("testdata", "routes.txt")
	if *updateRoutes {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Compared as counts: a route may be served by more than one program
	// (each service has its own /healthz).
	count := map[string]int{}
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		count[l]++
	}
	for _, l := range lines {
		count[l]--
	}
	for l, n := range count {
		switch {
		case n > 0:
			t.Errorf("route gone or its guard changed: %s", l)
		case n < 0:
			t.Errorf("new route or guard: %s", l)
		}
	}
}

func duplicates(sorted []string) string {
	for i := 1; i < len(sorted); i++ {
		a, b := strings.SplitN(sorted[i-1], "\t", 2)[0], strings.SplitN(sorted[i], "\t", 2)[0]
		if a == b {
			return a
		}
	}
	return ""
}

// Layers of the backend. A package may import its own layer's foundations
// and anything below, never above; feature services do not import each
// other.
var (
	// foundation: shared types and plumbing every other layer may use.
	foundation = []string{"db", "internal/core", "internal/config", "internal/secret", "internal/eventbus", "internal/auth",
		"internal/health", "internal/fetcher", "internal/skillpkg", "internal/store", "internal/store/dbgen",
		"internal/tools", "internal/provider", "internal/prompts", "internal/module", "internal/module/moduletest", "internal/toolcfg", "internal/runlimits", "internal/settings", "internal/runrec"}
	// features: one capability each, used by the orchestrator and the API.
	features = []string{"internal/remote", "internal/vault", "internal/plugins", "internal/sandbox", "internal/dossier",
		"internal/cost", "internal/kb", "internal/skills"}
	// app: what assembles features into runs and serves them.
	app = []string{"internal/orchestrator", "internal/api"}
)

// knownExceptions are imports that break a rule today and are to be removed;
// each names the step of the module refactor that removes it.
var knownExceptions = map[string]string{
	"internal/sandbox -> internal/kb": "kb.Match scores file names; moves to a neutral package with the sandbox module",
}

// featureOf is the feature a package belongs to: the feature's own package
// or one under it (its module, its test doubles).
func featureOf(rel string) string {
	for _, f := range features {
		if rel == f || strings.HasPrefix(rel, f+"/") {
			return f
		}
	}
	return ""
}

func layerOf(rel string) string {
	switch {
	case slices.Contains(foundation, rel):
		return "foundation"
	case featureOf(rel) != "":
		return "feature"
	case slices.Contains(app, rel):
		return "app"
	case strings.HasPrefix(rel, "cmd/"):
		return "cmd"
	case rel == "internal/archtest":
		return "test"
	}
	return ""
}

// TestImportRules keeps the dependency direction: foundation ← features ←
// app ← cmd, features independent of each other, and only the API and the
// server command using the orchestrator.
func TestImportRules(t *testing.T) {
	_, pkgs := load(t)
	seen := map[string]bool{}
	for _, p := range pkgs {
		from := layerOf(p.rel)
		if from == "" {
			t.Errorf("%s belongs to no layer: add it to foundation, features or app in arch_test.go", p.rel)
			continue
		}
		imports := map[string]bool{}
		for _, f := range p.files {
			for _, im := range f.Imports {
				path, _ := strconv.Unquote(im.Path.Value)
				if rel, ok := strings.CutPrefix(path, module); ok {
					imports[rel] = true
				}
			}
		}
		for to := range imports {
			edge := p.rel + " -> " + to
			if why := rule(p.rel, from, to, layerOf(to)); why != "" {
				if _, ok := knownExceptions[edge]; ok {
					seen[edge] = true
					continue
				}
				t.Errorf("%s: %s", edge, why)
			}
		}
	}
	for edge := range knownExceptions {
		if !seen[edge] {
			t.Errorf("%s is gone: remove it from knownExceptions", edge)
		}
	}
}

func rule(from, fromLayer, to, toLayer string) string {
	rank := map[string]int{"foundation": 0, "feature": 1, "app": 2, "cmd": 3}
	switch {
	case toLayer == "":
		return "imports a package that belongs to no layer"
	case toLayer == "cmd":
		return "nothing imports a command"
	case fromLayer == "feature" && toLayer == "feature" && featureOf(from) != featureOf(to):
		return "feature services do not import each other"
	case to == "internal/orchestrator" && from != "internal/api" && !strings.HasPrefix(from, "cmd/"):
		return "only the API and the commands use the orchestrator"
	case to == "internal/api" && !strings.HasPrefix(from, "cmd/"):
		return "only the commands use the API"
	case rank[toLayer] > rank[fromLayer]:
		return "imports a layer above its own (" + fromLayer + " -> " + toLayer + ")"
	}
	return ""
}
