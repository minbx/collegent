package skillpkg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// GitHub fetches a skill folder from a public GitHub repository through the
// contents API, file by file, within the package limits. Only github.com
// addresses are accepted, and files are downloaded only from GitHub's own
// hosts, so an import cannot be pointed at an address inside the network.
type GitHub struct {
	Client  *http.Client
	APIBase string // https://api.github.com; a test server in tests
	// RawHosts are the hosts files may be downloaded from.
	RawHosts []string
}

// NewGitHub is the client for github.com.
func NewGitHub() *GitHub {
	return &GitHub{
		Client:   &http.Client{Timeout: 60 * time.Second},
		APIBase:  "https://api.github.com",
		RawHosts: []string{"raw.githubusercontent.com"},
	}
}

// Location is a folder of a repository.
type Location struct {
	Owner, Repo, Ref, Path string
}

func (l Location) String() string {
	s := "https://github.com/" + l.Owner + "/" + l.Repo
	if l.Ref != "" || l.Path != "" {
		ref := l.Ref
		if ref == "" {
			ref = "HEAD"
		}
		s += "/tree/" + ref
		if l.Path != "" {
			s += "/" + l.Path
		}
	}
	return s
}

// ParseURL accepts the address of a skill folder on github.com:
//
//	https://github.com/OWNER/REPO                         (the repository root)
//	https://github.com/OWNER/REPO/tree/REF/PATH/TO/SKILL  (a folder)
//	https://github.com/OWNER/REPO/blob/REF/PATH/SKILL.md  (its SKILL.md)
//
// REF is one path segment (a branch or tag name with a slash is not supported).
func ParseURL(raw string) (Location, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || (u.Host != "github.com" && u.Host != "www.github.com") {
		return Location{}, invalid("Only https://github.com/… addresses are accepted")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return Location{}, invalid("The address must name a repository: https://github.com/OWNER/REPO/tree/BRANCH/DIR")
	}
	loc := Location{Owner: parts[0], Repo: strings.TrimSuffix(parts[1], ".git")}
	if len(parts) == 2 {
		return loc, nil
	}
	if len(parts) < 4 || (parts[2] != "tree" && parts[2] != "blob") {
		return Location{}, invalid("A directory address is needed: https://github.com/OWNER/REPO/tree/BRANCH/DIR")
	}
	loc.Ref = parts[3]
	rest := parts[4:]
	if parts[2] == "blob" {
		if len(rest) == 0 || rest[len(rest)-1] != "SKILL.md" {
			return Location{}, invalid("The only file address accepted is SKILL.md; or give the address of its directory")
		}
		rest = rest[:len(rest)-1]
	}
	for _, s := range rest {
		if s == "" || s == "." || s == ".." {
			return Location{}, invalid("Invalid directory path")
		}
	}
	loc.Path = strings.Join(rest, "/")
	return loc, nil
}

type ghEntry struct {
	Type        string `json:"type"`
	Path        string `json:"path"`
	Size        int    `json:"size"`
	DownloadURL string `json:"download_url"`
}

// Fetch downloads the folder's files and reads them as a package.
func (g *GitHub) Fetch(ctx context.Context, loc Location) (Package, error) {
	files := map[string][]byte{}
	total := 0
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		if depth > 5 {
			return invalid("The directories are nested too deeply")
		}
		entries, err := g.list(ctx, loc, dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			rel := strings.TrimPrefix(strings.TrimPrefix(e.Path, loc.Path), "/")
			switch e.Type {
			case "dir":
				if err := walk(e.Path, depth+1); err != nil {
					return err
				}
			case "file":
				if len(files) >= MaxFiles {
					return invalid("More than %d files", MaxFiles)
				}
				if e.Size > MaxFileBytes {
					return invalid("%s is over %d KiB; the package is not imported (files are never skipped unchecked)", rel, MaxFileBytes>>10)
				}
				total += e.Size
				if total > MaxTotal {
					return invalid("The total size is over %d MiB", MaxTotal>>20)
				}
				b, err := g.download(ctx, e.DownloadURL)
				if err != nil {
					return fmt.Errorf("%s：%w", rel, err)
				}
				files[rel] = b
			default:
				return invalid("The package has a symbolic link or submodule: %s", rel)
			}
		}
		return nil
	}
	if err := walk(loc.Path, 0); err != nil {
		return Package{}, err
	}
	return FromFiles(files)
}

func (g *GitHub) list(ctx context.Context, loc Location, dir string) ([]ghEntry, error) {
	u := g.APIBase + "/repos/" + url.PathEscape(loc.Owner) + "/" + url.PathEscape(loc.Repo) + "/contents"
	if dir != "" {
		u += "/" + escapePath(dir)
	}
	if loc.Ref != "" && loc.Ref != "HEAD" {
		u += "?ref=" + url.QueryEscape(loc.Ref)
	}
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
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, invalid("GitHub has no such directory (or the repository is not public)")
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return nil, fmt.Errorf("GitHub 拒绝了请求（多半是未登录的请求每小时 60 次的限额用完了），稍后再试：HTTP %d", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GitHub 返回 HTTP %d", resp.StatusCode)
	}
	var entries []ghEntry
	if err := json.Unmarshal(body, &entries); err != nil {
		// A file path gives one object, not a list.
		return nil, invalid("This address is a file, not a directory")
	}
	return entries, nil
}

func (g *GitHub) download(ctx context.Context, raw string) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && !g.testHost(u.Host)) || !g.allowed(u.Host) {
		return nil, invalid("The download address is not on GitHub: %q", raw)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Collegent-skill-import")
	resp, err := g.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载返回 HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxFileBytes {
		return nil, invalid("The file is over %d KiB and is not imported", MaxFileBytes>>10)
	}
	return b, nil
}

func (g *GitHub) allowed(host string) bool {
	for _, h := range g.RawHosts {
		if host == h {
			return true
		}
	}
	return false
}

// testHost: a plain-http download host is allowed only when it is one of the
// configured hosts and the API itself is plain http (a test server).
func (g *GitHub) testHost(host string) bool {
	return strings.HasPrefix(g.APIBase, "http://") && g.allowed(host)
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}
