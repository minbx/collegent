package orchestrator

import (
	"context"
	"slices"
	"testing"

	"github.com/minbx/collegent/internal/tools"
)

// The first start_run after create_team used to fail: teams was optional in
// the schema, so models left it out or wrote "team". teams is required now and
// the singular spelling is caught without being advertised.
func TestStartRunSchemaRequiresTeams(t *testing.T) {
	spec := tools.NewFunc("start_run", "", func(context.Context, tools.Env, startRunInput) (string, error) { return "", nil }).Spec()
	req, _ := spec.Schema["required"].([]string)
	if !slices.Contains(req, "teams") {
		t.Fatalf("teams is not required: %v", req)
	}
	props, _ := spec.Schema["properties"].(map[string]any)
	if _, ok := props["team"]; ok {
		t.Fatal(`the catch-all "team" field is in the schema`)
	}
	if _, ok := props["teams"]; !ok {
		t.Fatal("teams is missing from the schema")
	}
}
