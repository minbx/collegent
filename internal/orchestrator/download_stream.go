package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/tools"
)

// Downloads that go straight to an agent's computer (the host in native
// mode, a remote computer): curl writes the file there as it arrives, so
// there is no size limit. The platform's own download holds a file in memory
// and stopped at 25 MB (run 01a250a5…ad4e: a member could not get rockyou.txt
// for a password crack).
const (
	streamTimeoutSec = 30 * 60 // a large file over a slow link
	streamTextBytes  = 1 << 20 // a downloaded text file up to this size is kept in its source record
)

// sq quotes a string for sh.
func sq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

// downloadName is the file name of a URL, for a download saved without one.
func downloadName(raw string) string {
	name := ""
	if u, err := url.Parse(raw); err == nil {
		name = path.Base(u.Path)
		if v, err := url.PathUnescape(name); err == nil {
			name = v
		}
	}
	if name == "/" {
		name = ""
	}
	name = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r < ' ' {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." || name == "/" {
		name = "download"
	}
	return name
}

// curlCommand downloads rawURL to dest and prints the final URL, the content
// type and the size, one per line.
func curlCommand(rawURL, dest string) string {
	return fmt.Sprintf(`d=%s; mkdir -p "$(dirname "$d")" || exit 3
command -v curl >/dev/null 2>&1 || { echo "curl is not installed on this computer" >&2; exit 4; }
curl -sSL --fail --max-redirs 10 --connect-timeout 30 -A 'Mozilla/5.0 (X11; Linux x86_64)' -o "$d" -w '%%{url_effective}\n%%{content_type}\n%%{size_download}\n' %s`, sq(dest), sq(rawURL))
}

type streamed struct {
	finalURL, contentType string
	size                  int64
}

// parseCurl reads what curlCommand printed.
func parseCurl(res remote.Result) (streamed, error) {
	if res.TimedOut {
		return streamed{}, errors.New("the download did not finish in time")
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = fmt.Sprintf("curl exit %d", res.ExitCode)
		}
		return streamed{}, errors.New("download failed: " + msg)
	}
	lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
	if len(lines) < 3 {
		return streamed{}, errors.New("download failed: no result from curl")
	}
	n := len(lines)
	size, _ := strconv.ParseFloat(strings.TrimSpace(lines[n-1]), 64)
	ct := strings.TrimSpace(lines[n-2])
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	return streamed{finalURL: strings.TrimSpace(lines[n-3]), contentType: ct, size: int64(size)}, nil
}

// streamDownload checks the URL against the domain rules, has run download
// it to dest on the agent's computer, checks where it was redirected to
// (removing the file when that is not allowed) and records it as a source.
// read returns the start of the saved file, for a text file's source record.
func streamDownload(ctx context.Context, d *tools.Downloader, env tools.Env, rawURL, dest string,
	run func(cmd string) (remote.Result, error), read func(max int) (string, bool)) (streamed, string, error) {
	if why := d.Check(rawURL); why != "" {
		return streamed{}, "", errors.New(why)
	}
	res, err := run(curlCommand(rawURL, dest))
	if err != nil {
		return streamed{}, "", err
	}
	got, err := parseCurl(res)
	if err != nil {
		return streamed{}, "", err
	}
	if got.finalURL == "" {
		got.finalURL = rawURL
	}
	if why := d.Check(got.finalURL); why != "" {
		_, _ = run("rm -f " + sq(dest))
		return streamed{}, "", fmt.Errorf("the file redirected to %s: %s", got.finalURL, why)
	}
	text := ""
	if got.size <= streamTextBytes && read != nil {
		if t, ok := read(streamTextBytes); ok {
			text = t
		}
	}
	id, err := d.Record(ctx, env, rawURL, got.finalURL, path.Base(dest), got.contentType, got.size, text)
	if err != nil {
		return streamed{}, "", err
	}
	return got, id, nil
}
