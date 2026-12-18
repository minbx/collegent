package orchestrator

import (
	"errors"
	"fmt"
	"strings"

	"github.com/minbx/collegent/internal/core"
)

// Private briefs: material the user gives to one member alone. A team's
// communication cannot be tested while everyone can read everything (the
// shared NAS made exchanging findings optional in exercises 01a282a6…
// 01a282db: each member found what it needed itself); in a hidden-profile
// task (Stasser & Titus 1985) each member holds facts the others lack and
// only their pooling gives the answer. The brief goes into that member's
// instructions, not the leader's or the others'; members' commands cannot
// read each other's conversations.

const maxBriefRunes = 6000

type privateBriefInput struct {
	Member string `json:"member" jsonschema:"required" jsonschema_description:"The member's name in the team"`
	Text   string `json:"text" jsonschema:"required" jsonschema_description:"The material, as the user gave it (at most 6000 characters)"`
}

// privateBriefs checks the briefs against the team and returns them by
// member name.
func privateBriefs(in []privateBriefInput, teams []core.Team) (map[string]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(teams) != 1 {
		return nil, errors.New("private_briefs are for a single team")
	}
	names := map[string]bool{}
	for _, m := range teams[0].Config.Members {
		names[m.Name] = true
	}
	out := map[string]string{}
	for _, b := range in {
		name, text := strings.TrimSpace(b.Member), strings.TrimSpace(b.Text)
		switch {
		case !names[name]:
			var all []string
			for _, m := range teams[0].Config.Members {
				all = append(all, m.Name)
			}
			return nil, fmt.Errorf("private_briefs: %q is not a member of %s; members are: %s", name, teams[0].Name, strings.Join(all, ", "))
		case text == "":
			return nil, fmt.Errorf("private_briefs: the text for %s is empty", name)
		case len([]rune(text)) > maxBriefRunes:
			return nil, fmt.Errorf("private_briefs: the text for %s is longer than %d characters", name, maxBriefRunes)
		case out[name] != "":
			return nil, fmt.Errorf("private_briefs: %s is given twice", name)
		}
		out[name] = text
	}
	return out, nil
}

// briefsDetail tells the user, on the approval card, who gets what.
func briefsDetail(in []privateBriefInput) string {
	if len(in) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n【只发给个别队员的材料（队长和其他队员看不到）】")
	for _, x := range in {
		fmt.Fprintf(&b, "\n- 给 %s：%s", strings.TrimSpace(x.Member), clipLine(x.Text, 80))
	}
	return b.String()
}

// privateLine puts a member's own material into its instructions.
func privateLine(text string) string {
	if text == "" {
		return ""
	}
	return "\n\n【只发给你的材料】下面的内容只有你拿到，队长和其他队员都看不到；团队用得上的话，由你决定怎么告诉他们。\n" + text
}
