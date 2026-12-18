package store

import (
	"context"
	"errors"
	"os"
	"testing"
)

// Imported skills on a real database (opt-in; deleted at the end): stored as
// pending with their files, the same files twice is refused, a taken name gets
// a suffix, and only a reviewed one can be enabled.
func TestSkillImportLive(t *testing.T) {
	if os.Getenv("MULTIAGENT_LIVE_DB") == "" {
		t.Skip("set MULTIAGENT_LIVE_DB=1 to run against the live database")
	}
	ctx := context.Background()
	dsn := os.Getenv("DATABASE_URL")
	st, err := Open(ctx, dsn)
	if err != nil {
		t.Skipf("live database not reachable: %v", err)
	}
	defer st.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var proj string
	must(st.pool.QueryRow(ctx, `INSERT INTO projects (name) VALUES ('skill-import-test') RETURNING id::text`).Scan(&proj))
	var ids []string
	t.Cleanup(func() {
		c, err := Open(context.Background(), dsn)
		if err != nil {
			return
		}
		defer c.Close()
		for _, id := range ids {
			c.pool.Exec(context.Background(), `DELETE FROM skills WHERE id = $1`, id) //nolint:errcheck
		}
		c.pool.Exec(context.Background(), `DELETE FROM projects WHERE id = $1::uuid`, proj) //nolint:errcheck
	})
	in := ImportedSkill{
		Name: "frontend-design-test", Title: "frontend-design-test", Description: "d", Body: "# b\n",
		Source: "https://github.com/o/r/tree/main/x", Fingerprint: "fp-1", License: "Apache-2.0",
		Meta: []byte(`{"flags":[]}`),
		Files: []ImportedFile{
			{Path: "SKILL.md", Content: []byte("---\nname: frontend-design-test\n---\n# b\n"), SHA256: "a", Text: true},
			{Path: "assets/logo.png", Content: []byte{0x89, 0}, SHA256: "b", Text: false},
		},
	}
	k, err := st.ImportSkill(ctx, in, "")
	must(err)
	ids = append(ids, k.ID)
	if k.Status != SkillPending || k.Origin != "imported" || k.Name != "frontend-design-test" || k.Source != in.Source || k.Fingerprint != "fp-1" || k.License != "Apache-2.0" {
		t.Fatalf("imported: %+v", k)
	}
	var dup ErrSkillDuplicate
	if _, err := st.ImportSkill(ctx, in, ""); !errors.As(err, &dup) || dup.ID != k.ID {
		t.Fatalf("same files twice: %v", err)
	}
	in2 := in
	in2.Fingerprint = "fp-2"
	k2, err := st.ImportSkill(ctx, in2, "")
	must(err)
	ids = append(ids, k2.ID)
	if k2.Name != "frontend-design-test-2" {
		t.Fatalf("taken name: %q", k2.Name)
	}
	fs, err := st.SkillFiles(ctx, k.ID)
	must(err)
	if len(fs) != 2 || fs[0].Path != "SKILL.md" || !fs[0].Text || fs[1].Text || fs[1].Size != 2 {
		t.Fatalf("files: %+v", fs)
	}
	b, text, err := st.SkillFileContent(ctx, k.ID, "SKILL.md")
	must(err)
	if !text || string(b) != string(in.Files[0].Content) {
		t.Fatalf("content: %q", b)
	}
	if _, _, err := st.SkillFileContent(ctx, k.ID, "nope.md"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing file: %v", err)
	}
	if err := st.SetProjectSkill(ctx, proj, k.ID, "", true); !errors.Is(err, ErrSkillState) {
		t.Fatalf("enable before review: %v", err)
	}
	_, err = st.ReviewSkill(ctx, k.ID, "")
	must(err)
	must(st.SetProjectSkill(ctx, proj, k.ID, "", true))
	got, err := st.ProjectSkillByName(ctx, proj, "frontend-design-test")
	must(err)
	if got.Origin != "imported" || got.Body != "# b\n" {
		t.Fatalf("by name: %+v", got)
	}
	// Retired, the same files may come in again.
	_, err = st.RetireSkill(ctx, k.ID)
	must(err)
	k3, err := st.ImportSkill(ctx, in, "")
	must(err)
	ids = append(ids, k3.ID)
}
