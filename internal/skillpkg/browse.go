package skillpkg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
)

// Listing is one skill found in a repository: where it is and what its
// SKILL.md says it is for.
type Listing struct {
	Path        string `json:"path"`
	URL         string `json:"url"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	// Problem: why this folder could not be imported as it is.
	Problem string `json:"problem,omitempty"`
}

// MaxListings caps one browse: each listed skill costs a download.
const MaxListings = 60

// Browse lists the skill folders (folders with a SKILL.md) under loc, with the
// name and description from each SKILL.md. It reads the repository tree in one
// API call and each SKILL.md from GitHub's file host.
func (g *GitHub) Browse(ctx context.Context, loc Location) ([]Listing, error) {
	ref := loc.Ref
	if ref == "" {
		ref = "HEAD"
	}
	u := g.APIBase + "/repos/" + url.PathEscape(loc.Owner) + "/" + url.PathEscape(loc.Repo) + "/git/trees/" + url.PathEscape(ref) + "?recursive=1"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Collegent-skill-import")
	resp, err := g.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连不上 GitHub：%w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, invalid("GitHub has no such repository or branch (or the repository is not public)")
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return nil, fmt.Errorf("GitHub 拒绝了请求（多半是未登录的请求每小时 60 次的限额用完了），稍后再试：HTTP %d", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GitHub 返回 HTTP %d", resp.StatusCode)
	}
	var tree struct {
		Tree []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		} `json:"tree"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(body, &tree); err != nil {
		return nil, fmt.Errorf("GitHub 的回复读不出：%w", err)
	}
	prefix := strings.Trim(loc.Path, "/")
	var dirs []string
	for _, e := range tree.Tree {
		if e.Type != "blob" || path.Base(e.Path) != "SKILL.md" {
			continue
		}
		dir := path.Dir(e.Path)
		if dir == "." {
			dir = ""
		}
		if prefix != "" && dir != prefix && !strings.HasPrefix(dir, prefix+"/") {
			continue
		}
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	if len(dirs) > MaxListings {
		dirs = dirs[:MaxListings]
	}
	out := make([]Listing, 0, len(dirs))
	for _, dir := range dirs {
		l := Listing{Path: dir, URL: Location{Owner: loc.Owner, Repo: loc.Repo, Ref: ref, Path: dir}.String()}
		file := "SKILL.md"
		if dir != "" {
			file = dir + "/SKILL.md"
		}
		raw := g.rawBase() + "/" + url.PathEscape(loc.Owner) + "/" + url.PathEscape(loc.Repo) + "/" + url.PathEscape(ref) + "/" + escapePath(file)
		b, err := g.download(ctx, raw)
		if err != nil {
			l.Problem = err.Error()
			out = append(out, l)
			continue
		}
		pkg, err := FromFiles(map[string][]byte{"SKILL.md": b})
		if err != nil {
			l.Problem = strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")
		} else {
			l.Name, l.Description = pkg.Name, clip(pkg.Description, 300)
		}
		out = append(out, l)
	}
	if tree.Truncated && len(out) == 0 {
		return nil, invalid("The repository is too large for GitHub to list in full; give the address of the subdirectory the skill is in")
	}
	return out, nil
}

// rawBase is where files are downloaded from: GitHub's file host, or the
// test server.
func (g *GitHub) rawBase() string {
	if strings.HasPrefix(g.APIBase, "http://") {
		return g.APIBase + "/raw"
	}
	return "https://raw.githubusercontent.com"
}
