package remotemod

import "github.com/minbx/collegent/internal/core"

// The 远程电脑 page's request and response bodies (web/src/gen/remote.ts).

type RemoteOverview struct {
	Computers []core.RemoteComputer `json:"computers"`
	Grants    []RemoteGrant         `json:"grants"`
}

type RemoteGrant struct {
	TeamID     string `json:"team_id"`
	TeamName   string `json:"team_name"`
	ComputerID string `json:"computer_id"`
}

type TrustRequest struct {
	Fingerprint string `json:"fingerprint"`
}

type RemoteTestResult struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
	Error  string `json:"error,omitempty"`
}
