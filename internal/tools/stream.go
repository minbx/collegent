package tools

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
)

// Downloads that go straight to an agent's computer (the host in native
// mode, a remote computer): curl writes the file there as it arrives, so
// there is no size limit. The platform's own download holds a file in memory
// and stopped at 25 MB (run 01a250a5…ad4e: a member could not get rockyou.txt
// for a password crack).
const (
	StreamTimeoutSec = 30 * 60 // a large file over a slow link
	streamTextBytes  = 1 << 20 // a downloaded text file up to this size is kept in its source record
)

// ShellResult is what a command run on an agent's computer printed.
type ShellResult struct {
	Stdout, Stderr string
	ExitCode       int
	TimedOut       bool
}

// sq quotes a string for sh.
func sq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

// DownloadName is the file name of a URL, for a download saved without one.
func DownloadName(raw string) string {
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

type Streamed struct {
	FinalURL, ContentType string
	Size                  int64
}

// parseCurl reads what curlCommand printed.
func parseCurl(res ShellResult) (Streamed, error) {
	if res.TimedOut {
		return Streamed{}, errors.New("the download did not finish in time")
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = fmt.Sprintf("curl exit %d", res.ExitCode)
		}
		return Streamed{}, errors.New("download failed: " + msg)
	}
	lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
	if len(lines) < 3 {
		return Streamed{}, errors.New("download failed: no result from curl")
	}
	n := len(lines)
	size, _ := strconv.ParseFloat(strings.TrimSpace(lines[n-1]), 64)
	ct := strings.TrimSpace(lines[n-2])
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	return Streamed{FinalURL: strings.TrimSpace(lines[n-3]), ContentType: ct, Size: int64(size)}, nil
}

// StreamDownload checks the URL against the domain rules, has run download
// it to dest on the agent's computer, checks where it was redirected to
// (removing the file when that is not allowed) and records it as a source.
// read returns the start of the saved file, for a text file's source record.
func StreamDownload(ctx context.Context, d *Downloader, env Env, rawURL, dest string,
	run func(cmd string) (ShellResult, error), read func(max int) (string, bool)) (Streamed, string, error) {
	if why := d.Check(rawURL); why != "" {
		return Streamed{}, "", errors.New(why)
	}
	res, err := run(curlCommand(rawURL, dest))
	if err != nil {
		return Streamed{}, "", err
	}
	got, err := parseCurl(res)
	if err != nil {
		return Streamed{}, "", err
	}
	if got.FinalURL == "" {
		got.FinalURL = rawURL
	}
	if why := d.Check(got.FinalURL); why != "" {
		_, _ = run("rm -f " + sq(dest))
		return Streamed{}, "", fmt.Errorf("the file redirected to %s: %s", got.FinalURL, why)
	}
	text := ""
	if got.Size <= streamTextBytes && read != nil {
		if t, ok := read(streamTextBytes); ok {
			text = t
		}
	}
	id, err := d.Record(ctx, env, rawURL, got.FinalURL, path.Base(dest), got.ContentType, got.Size, text)
	if err != nil {
		return Streamed{}, "", err
	}
	return got, id, nil
}

// Clip keeps the start and end of long output.
func Clip(s string, max int) (string, bool) {
	r := []rune(s)
	if len(r) <= max {
		return s, false
	}
	head := max * 2 / 3
	return string(r[:head]) + fmt.Sprintf("\n…（省略 %d 个字符）…\n", len(r)-max) + string(r[len(r)-(max-head):]), true
}
