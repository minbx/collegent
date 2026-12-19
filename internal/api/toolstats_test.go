package api

import (
	"testing"

	"github.com/minbx/collegent/internal/orchestrator"

	"github.com/minbx/collegent/internal/core"
)

func TestMadeUpToolNamesAreOneRow(t *testing.T) {
	got := foldUnknownTools([]core.ToolStat{
		{Name: "web_fetch", Calls: 40, Errors: 2, AvgMS: 900},
		{Name: "ERROR: HTTP 404", Calls: 106, Errors: 106},
		{Name: `ERROR: unknown tool "ERROR: HTTP 404"`, Calls: 14, Errors: 14},
	}, orchestrator.Catalog())
	if len(got) != 2 || got[0].Name != "web_fetch" {
		t.Fatalf("real tools stay as they are: %+v", got)
	}
	bad := got[1]
	if !bad.Invalid || bad.Calls != 120 || bad.Errors != 120 || len(bad.Examples) != 2 {
		t.Fatalf("made-up names fold into one row: %+v", bad)
	}
}
