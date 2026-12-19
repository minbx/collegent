package pluginmod

import "github.com/minbx/collegent/internal/core"

// The 插件 page's request and response bodies (web/src/gen/plugins.ts).

// PluginOverview is the plugins page: the plugins and which teams may use them.
type PluginOverview struct {
	Plugins []core.Plugin `json:"plugins"`
	Grants  []PluginGrant `json:"grants"`
}

type PluginGrant struct {
	TeamID   string `json:"team_id"`
	TeamName string `json:"team_name"`
	PluginID string `json:"plugin_id"`
}

// PluginInput saves a plugin. Headers: a value sets the header, null or ""
// removes it, a header not named keeps its stored value (values are never
// sent back to the browser).
type PluginInput struct {
	core.Plugin `tstype:",extends"`
	Headers     map[string]*string `json:"headers,omitempty" tstype:"{ [key: string]: string | null }"`
}

type PluginPolicyInput struct {
	Policy core.PluginPolicy `json:"policy"`
}
