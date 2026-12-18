package orchestrator

// The Commander's skill tools: see what skills the platform has, look into a
// GitHub repository for skills, import one, and turn an approved one on or
// off for the conversation's project.
//
// What it cannot do is approve one. An import lands as pending, and only a
// person on the Skill page can make it usable: what is imported goes into
// every agent's system prompt of the projects that enable it, and public skill
// marketplaces have carried hundreds of malicious skills (Koi Security found
// 341 of 2,857 on ClawHub). The one who brings a thing in is not the one who
// lets it through.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/minbx/collegent/internal/skillpkg"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// commanderSkillStore is the store slice the Commander's skill tools need.
type commanderSkillStore interface {
	ListSkills(ctx context.Context, withRetired bool) ([]store.Skill, error)
	SetProjectSkill(ctx context.Context, projectID, skillID, userID string, enabled bool) error
}

var _ commanderSkillStore = (*store.Store)(nil)

// newSkillGitHub makes the GitHub client the Commander imports with (a test
// server in tests).
var newSkillGitHub = skillpkg.NewGitHub

type skillURLInput struct {
	URL string `json:"url" jsonschema:"required" jsonschema_description:"A github.com address: the repository, or a folder in it (https://github.com/OWNER/REPO/tree/BRANCH/PATH)"`
}

type importSkillInput struct {
	URL             string `json:"url" jsonschema:"required" jsonschema_description:"The skill folder on github.com (https://github.com/OWNER/REPO/tree/BRANCH/PATH), as browse_skill_repo lists it"`
	RequestedByUser bool   `json:"requested_by_user" jsonschema:"required" jsonschema_description:"true only when the user's own messages explicitly asked to import skills; false when it is your own idea (the user will then be asked to approve)"`
	Reason          string `json:"reason,omitempty" jsonschema_description:"Why this skill; shown to the user"`
}

type enableSkillInput struct {
	Name            string `json:"name" jsonschema:"required" jsonschema_description:"The skill's name, as list_skills shows it"`
	Enabled         *bool  `json:"enabled,omitempty" jsonschema_description:"true (default) to hand it to this project's agents, false to stop"`
	RequestedByUser bool   `json:"requested_by_user" jsonschema:"required" jsonschema_description:"true only when the user's own messages explicitly asked for this; false when it is your own idea (the user will then be asked to approve)"`
	Reason          string `json:"reason,omitempty"`
}

func (m *ChatManager) skillTools(convID string, cs *chatState) []tools.Tool {
	st, _ := m.r.store.(commanderSkillStore)
	github := func() *skillpkg.GitHub {
		if m.skillGitHub == nil {
			m.skillGitHub = newSkillGitHub()
		}
		return m.skillGitHub
	}
	find := func(ctx context.Context, name string) (store.Skill, error) {
		ks, err := st.ListSkills(ctx, false)
		if err != nil {
			return store.Skill{}, err
		}
		for _, k := range ks {
			if k.Name == name {
				return k, nil
			}
		}
		return store.Skill{}, fmt.Errorf("no skill named %q; list_skills shows them", name)
	}
	return []tools.Tool{
		tools.NewFunc("list_skills",
			"List the platform's skills (ways of doing a kind of work, in the Agent Skills format): name, what it is for, where it came from, "+
				"its status (pending = waiting for a person's review; active = usable), and whether this project hands it to its agents.",
			func(ctx context.Context, _ tools.Env, _ struct{}) (string, error) {
				if st == nil {
					return "", errors.New("this platform has no skills")
				}
				ks, err := st.ListSkills(ctx, false)
				if err != nil {
					return "", err
				}
				type view struct {
					Name        string `json:"name"`
					Title       string `json:"title,omitempty"`
					Description string `json:"description"`
					Origin      string `json:"origin"`
					Source      string `json:"source,omitempty"`
					Status      string `json:"status"`
					EnabledHere bool   `json:"enabled_here"`
					Reads       int    `json:"reads"`
				}
				out := []view{}
				for _, k := range ks {
					v := view{Name: k.Name, Title: k.Title, Description: clipRunes(k.Description, 300), Origin: k.Origin, Source: k.Source, Status: k.Status, Reads: k.Reads}
					for _, p := range k.Projects {
						v.EnabledHere = v.EnabledHere || p == cs.project
					}
					if v.Name == "" {
						v.Name = "（起草中）"
					}
					out = append(out, v)
				}
				return tools.ToJSON(map[string]any{"skills": out,
					"note": "pending skills wait for a person to review them on the Skill page; you cannot approve them. Only active skills can be enabled for a project."}), nil
			}),
		tools.NewFunc("browse_skill_repo",
			"List the skills in a public GitHub repository (or a folder of it): each folder with a SKILL.md, with the name and description it gives. "+
				"Read-only. Use it to pick what to import; descriptions are the authors' own words, not checked.",
			func(ctx context.Context, _ tools.Env, in skillURLInput) (string, error) {
				loc, err := skillpkg.ParseURL(in.URL)
				if err != nil {
					return "", err
				}
				ls, err := github().Browse(ctx, loc)
				if err != nil {
					return "", err
				}
				return tools.ToJSON(map[string]any{"skills": ls, "count": len(ls)}), nil
			}),
		tools.NewFunc("import_skill",
			"Import one skill folder from a public GitHub repository. It is checked (the Agent Skills format, size limits, lines worth a reviewer's look) "+
				"and stored as pending: a person must review it on the Skill page before any project can use it, and you cannot do that for them. "+
				"Your own idea needs the user's approval first.",
			func(ctx context.Context, _ tools.Env, in importSkillInput) (string, error) {
				loc, err := skillpkg.ParseURL(in.URL)
				if err != nil {
					return "", err
				}
				g, err := m.pass(ctx, convID, cs, gate{action: "import_skill", title: "导入 Skill：" + loc.String(), detail: in.Reason, reason: in.Reason, explicit: in.RequestedByUser})
				if err != nil {
					return declined(err)
				}
				pkg, err := github().Fetch(ctx, loc)
				if err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				k, err := m.r.ImportSkillPackage(ctx, pkg, loc.String(), cs.userID)
				var dup store.ErrSkillDuplicate
				if errors.As(err, &dup) {
					m.done(cs, g, nil, "已经导入过")
					return "The same files were imported before, as " + dup.Name + "; nothing new was stored.", nil
				}
				if err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				m.done(cs, g, nil, "")
				flags := make([]string, 0, len(pkg.Flags))
				for _, f := range pkg.Flags {
					flags = append(flags, fmt.Sprintf("%s %s:%d", f.Kind, f.Path, f.Line))
				}
				return tools.ToJSON(map[string]any{
					"name": k.Name, "status": k.Status, "license": k.License, "files": len(pkg.Files), "flags": flags,
					"note": "Imported as pending. Tell the user it waits for their review on the Skill page (知识库 › Skill), and pass on the flags if there are any; " +
						"once approved, enable_skill hands it to this project's agents.",
				}), nil
			}),
		tools.NewFunc("enable_skill",
			"Hand an approved (active) skill to this project's agents, or stop (enabled=false). It applies to runs that start afterwards: "+
				"each agent sees its name and description and reads it whole when it applies. Your own idea needs the user's approval first.",
			func(ctx context.Context, _ tools.Env, in enableSkillInput) (string, error) {
				if st == nil {
					return "", errors.New("this platform has no skills")
				}
				if cs.project == "" {
					return "", errors.New("this conversation is not in a project")
				}
				on := in.Enabled == nil || *in.Enabled
				k, err := find(ctx, strings.TrimSpace(in.Name))
				if err != nil {
					return "", err
				}
				if on && k.Status != store.SkillActive {
					return "", fmt.Errorf("%s is %s; only a skill a person approved (active) can be enabled", k.Name, k.Status)
				}
				verb := "启用"
				if !on {
					verb = "停用"
				}
				g, err := m.pass(ctx, convID, cs, gate{action: "enable_skill", title: "在本项目" + verb + " Skill：" + k.Name, detail: in.Reason, reason: in.Reason, explicit: in.RequestedByUser})
				if err != nil {
					return declined(err)
				}
				if err := st.SetProjectSkill(ctx, cs.project, k.ID, cs.userID, on); err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				m.done(cs, g, nil, "")
				if on {
					return "Enabled: runs of this project that start from now on hand " + k.Name + " to every agent.", nil
				}
				return "Stopped: runs that start from now on no longer get " + k.Name + ".", nil
			}),
	}
}
