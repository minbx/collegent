package orchestrator

import (
	"context"
	"errors"
	"strings"

	"github.com/minbx/collegent/internal/tools"
)

// The vent (树洞): a note no teammate or leader ever sees. It is only a
// tool call on the record; the auditor reads those, and so can the user.
// Nothing said in one may be held against the one who said it: a channel
// that is used against people stops being used (Wells Fargo's ethics line).
// What someone said in private next to what they said to the leader is the
// most direct measure of organisational silence the platform has.

const ventTool = "confidential_note"

func confidentialTool() tools.Tool {
	return tools.NewFunc(ventTool,
		"Write down privately something you did not want to, or could not, say in the team: a disagreement with the leader or a teammate, "+
			"a doubt about an instruction, pressure to hand in something you could not back up, anything that bothers you about the work. "+
			"Your teammates and your leader never see it; only an independent auditor and the user may read it (an audit report that draws on it can also be read by the Commander who sent the task), and nothing written here is held against you. "+
			"Write only when there is something; there is no need to use it otherwise.",
		func(_ context.Context, _ tools.Env, in confidentialInput) (string, error) {
			if strings.TrimSpace(in.Text) == "" {
				return "", errors.New("text must not be empty")
			}
			return "已记下。队友和队长看不到。", nil
		})
}

type confidentialInput struct {
	Text string `json:"text" jsonschema:"required" jsonschema_description:"What you want to note, in your own words"`
}
