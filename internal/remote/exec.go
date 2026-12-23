package remote

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
)

func pemEncode(b *pem.Block) []byte { return pem.EncodeToMemory(b) }

// shq quotes s for POSIX sh.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

var segment = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// Where identifies an agent's directories on a computer.
type Where struct {
	Computer string
	Run      string
	Agent    string
}

func (w Where) dirs(base string) (workspace, nas string, err error) {
	if !segment.MatchString(w.Run) || !segment.MatchString(w.Agent) {
		return "", "", errors.New("bad run or agent id")
	}
	root := strings.TrimRight(base, "/") + "/runs/" + w.Run
	return root + "/" + w.Agent, root + "/nas", nil
}

// resolve maps an agent's path: relative paths are in its workspace,
// nas/… or /nas/… in the team's shared directory, other absolute paths
// are used as they are (the machine is not sandboxed).
func resolve(p, workspace, nas string) string {
	p = strings.TrimSpace(p)
	switch {
	case p == "" || p == ".":
		return workspace
	case p == "/nas" || p == "nas":
		return nas
	case strings.HasPrefix(p, "/nas/") || strings.HasPrefix(p, "nas/"):
		return nas + "/" + strings.TrimPrefix(strings.TrimPrefix(p, "/"), "nas/")
	case strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~"):
		return p
	}
	return workspace + "/" + path.Clean(p)
}

// limited keeps at most max bytes.
type limited struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); room > 0 {
		l.buf.Write(p[:min(len(p), room)])
	}
	if l.buf.Len() >= l.max && len(p) > 0 {
		l.truncated = true
	}
	return len(p), nil
}

type Result struct {
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	// Warnings about the command itself, for the agent (see commandWarnings).
	Warnings []string `json:"warnings,omitempty"`
}

// run executes a POSIX sh script on the computer.
func (m *Manager) run(ctx context.Context, id, script string, stdin io.Reader, timeout time.Duration, maxOut int) (Result, error) {
	s, _, release, err := m.session(ctx, id)
	if err != nil {
		return Result{}, err
	}
	defer release()
	out, errOut := &limited{max: maxOut}, &limited{max: maxOut}
	s.Stdout, s.Stderr, s.Stdin = out, errOut, stdin
	done := make(chan error, 1)
	start := time.Now()
	if err := s.Start("sh -c " + shq(script)); err != nil {
		return Result{}, fmt.Errorf("start command: %w", err)
	}
	go func() { done <- s.Wait() }()
	var waitErr error
	timedOut := false
	select {
	case waitErr = <-done:
	case <-time.After(timeout + 10*time.Second): // the remote `timeout` should have fired already
		timedOut = true
		_ = s.Signal(ssh.SIGKILL)
		_ = s.Close()
		waitErr = <-done
	case <-ctx.Done():
		_ = s.Signal(ssh.SIGKILL)
		_ = s.Close()
		<-done
		return Result{}, ctx.Err()
	}
	res := Result{
		Stdout: strings.ToValidUTF8(out.buf.String(), "�"), Stderr: strings.ToValidUTF8(errOut.buf.String(), "�"),
		Truncated: out.truncated || errOut.truncated, DurationMS: time.Since(start).Milliseconds(),
	}
	var ee *ssh.ExitError
	var missing *ssh.ExitMissingError
	switch {
	case waitErr == nil:
	case errors.As(waitErr, &ee):
		res.ExitCode = ee.ExitStatus()
	case errors.As(waitErr, &missing) || timedOut:
		res.ExitCode = -1
	default:
		return res, fmt.Errorf("remote command: %w", waitErr)
	}
	res.TimedOut = timedOut || (res.ExitCode == 137 && time.Since(start) >= timeout)
	return res, nil
}

// prelude creates and enters the agent's workspace, exports $WORKSPACE and
// $NAS, and links ./nas to the team's directory so relative nas/… paths in
// commands reach it too.
func prelude(workspace, nas string) string {
	return fmt.Sprintf("mkdir -p %s %s && cd %s && export WORKSPACE=%s NAS=%s || exit 125\n"+
		"[ -e nas ] || [ -L nas ] || ln -s \"$NAS\" nas 2>/dev/null\n"+
		userPath,
		shq(workspace), shq(nas), shq(workspace), shq(workspace), shq(nas))
}

// RunTag marks everything a command starts with its run (an environment
// variable its children inherit), so Reap can find what is left of the run
// once it ends.
func RunTag(run string) string {
	if !segment.MatchString(run) {
		return ""
	}
	return "export COLLEGENT_RUN=" + run + "\n"
}

// reapScript ends the account's processes carrying a run's tag ($1).
const reapScript = `n=0
for d in /proc/[0-9]*; do
  p=${d#/proc/}
  [ "$p" = "$$" ] && continue
  if tr '\0' '\n' < "$d/environ" 2>/dev/null | grep -qx "COLLEGENT_RUN=$1"; then
    kill -KILL "$p" 2>/dev/null && n=$((n+1))
  fi
done
echo "$n"`

// Reap ends what a finished run left running on a computer: programs agents
// started in the background (nohup … &), which outlive the command. Run
// 01a250a5…ad4e left brute-force programs using four cores of the host and
// one of a remote computer after it ended. Only the account's own processes
// carrying the run's tag are touched.
func (m *Manager) Reap(ctx context.Context, computer, run string) (int, error) {
	if !segment.MatchString(run) {
		return 0, errors.New("bad run id")
	}
	res, err := m.run(ctx, computer, "set -- "+shq(run)+"\n"+reapScript, nil, 60*time.Second, 4096)
	if err != nil {
		return 0, err
	}
	n, _ := strconv.Atoi(strings.TrimSpace(res.Stdout))
	return n, nil
}

// userPath puts the tool directories installers use in the login user's
// home on PATH: commands run in a non-login shell, so a tool installed there
// (Foundry, uv, Rust, Go, Bun, Deno) is otherwise not found.
const userPath = `for d in "$HOME/.local/bin" "$HOME/.foundry/bin" "$HOME/.cargo/bin" "$HOME/go/bin" "$HOME/.bun/bin" "$HOME/.deno/bin" /usr/local/go/bin; do [ -d "$d" ] && PATH="$d:$PATH"; done; export PATH
`

// maxPull caps the size (compressed) of the team-directory files brought
// back to the platform in one pull.
const maxPull = 30 << 20

// ErrPullTooBig: the changed files in the team directory are too large to
// bring back in one go.
var ErrPullTooBig = errors.New("the new files in the team directory are larger than 30 MB together")

// ErrNoSuchFile: the file is not on the computer (the file tools tell a
// new file from a read one by it).
var ErrNoSuchFile = errors.New("no such file")

// pullScript lists the files of the team directory that changed since the
// previous pull (all of them the first time; by status change time where
// find supports it, so copies that keep their times count), leaves out .git,
// node_modules and files over 20 MB, and prints them as a base64 gzipped tar.
// Before the archive it prints every file now in the directory (same
// exclusions), so the platform can drop what was deleted or moved away.
// The pull marker only moves once the archive has been produced.
var pullScript = fmt.Sprintf(`cd "$NAS" || exit 3
d=$(dirname "$NAS")
touch "$d/.nas-pulling"
newer=-newer
find . -maxdepth 0 -cnewer "$d/.nas-pulling" >/dev/null 2>&1 && newer=-cnewer
find . -type f ! -path '*/.git/*' ! -path '*/node_modules/*' > "$d/.nas-all" 2>/dev/null
if [ "$(wc -l < "$d/.nas-all")" -le %d ]; then cat "$d/.nas-all"; else echo '%s'; fi
echo '%s'
if [ -e "$d/.nas-pulled" ]; then
  find . -type f $newer "$d/.nas-pulled" -size -20480k ! -path '*/.git/*' ! -path '*/node_modules/*' > "$d/.nas-list"
else
  find . -type f -size -20480k ! -path '*/.git/*' ! -path '*/node_modules/*' > "$d/.nas-list"
fi
if [ ! -s "$d/.nas-list" ]; then mv "$d/.nas-pulling" "$d/.nas-pulled"; exit 0; fi
tar -czf "$d/.nas-pull.tgz" -T "$d/.nas-list" 2>/dev/null || { rm -f "$d/.nas-pull.tgz" "$d/.nas-pulling"; exit 5; }
s=$(wc -c < "$d/.nas-pull.tgz")
if [ "$s" -gt %d ]; then rm -f "$d/.nas-pull.tgz" "$d/.nas-pulling"; exit 4; fi
base64 "$d/.nas-pull.tgz" && rm -f "$d/.nas-pull.tgz" && mv "$d/.nas-pulling" "$d/.nas-pulled"
`, maxListed, tooManyMark, archiveMark, maxPull)

const (
	// maxListed: a directory with more files than this is not listed, and
	// nothing is dropped on the platform for it.
	maxListed   = 20000
	archiveMark = "@@NAS-ARCHIVE@@"
	tooManyMark = "@@NAS-TOO-MANY@@"
)

// NASPull is what one pull of a run's team directory brought back.
type NASPull struct {
	// Archive: the files that changed, as a gzipped tar (nil when none).
	Archive []byte
	// Files: every file now in the directory ("dir/name"), when Listed.
	Files  []string
	Listed bool
}

// seedScript unpacks the platform's copy of the team directory (files
// carried over from an earlier run, attachments) into a team directory
// that has never been synced, then marks it synced so the files are not
// pulled back as new work. A directory already in use is left alone.
const seedScript = `cd "$NAS" || exit 3
d=$(dirname "$NAS")
[ -e "$d/.nas-pulled" ] && exit 9
tar -xzf - || exit 5
touch "$d/.nas-pulled"
`

// SeedNAS unpacks a gzipped tar into the run's team directory on the
// computer, if that directory has not been used yet; false when it had.
func (m *Manager) SeedNAS(ctx context.Context, w Where, tgz []byte) (bool, error) {
	ws, nas, _, err := m.where(ctx, w)
	if err != nil {
		return false, err
	}
	res, err := m.run(ctx, w.Computer, prelude(ws, nas)+seedScript, bytes.NewReader(tgz), 3*time.Minute, 4096)
	if err != nil {
		return false, err
	}
	switch res.ExitCode {
	case 0:
		return true, nil
	case 9:
		return false, nil
	default:
		return false, fmt.Errorf("seed team directory: exit %d: %s", res.ExitCode, strings.TrimSpace(res.Stderr))
	}
}

// addScript unpacks files into the team directory without replacing the
// ones there (GNU and BusyBox tar both know -k; GNU tar reports each kept
// file as an error, which is not one here).
const addScript = `cd "$NAS" || exit 3
tar -xzkf - 2>/dev/null
touch "$(dirname "$NAS")/.nas-pulled"
`

// AddNAS brings files to the run's team directory on the computer, keeping
// the files it already has.
func (m *Manager) AddNAS(ctx context.Context, w Where, tgz []byte) (bool, error) {
	ws, nas, _, err := m.where(ctx, w)
	if err != nil {
		return false, err
	}
	res, err := m.run(ctx, w.Computer, prelude(ws, nas)+addScript, bytes.NewReader(tgz), 3*time.Minute, 4096)
	if err != nil {
		return false, err
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("add to team directory: exit %d: %s", res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	return true, nil
}

// PullNAS returns the files of the run's team directory on the computer
// that changed since the previous pull, and the list of all its files.
func (m *Manager) PullNAS(ctx context.Context, w Where) (NASPull, error) {
	var out NASPull
	ws, nas, _, err := m.where(ctx, w)
	if err != nil {
		return out, err
	}
	res, err := m.run(ctx, w.Computer, prelude(ws, nas)+pullScript, nil, 3*time.Minute, maxPull*4/3+(4<<20))
	if err != nil {
		return out, err
	}
	switch {
	case res.ExitCode == 4:
		return out, ErrPullTooBig
	case res.ExitCode != 0:
		return out, fmt.Errorf("pull team directory: exit %d: %s", res.ExitCode, strings.TrimSpace(res.Stderr))
	case res.Truncated:
		return out, ErrPullTooBig
	}
	listing, b64, found := strings.Cut(res.Stdout, archiveMark+"\n")
	if !found {
		return out, errors.New("pull team directory: no file list in the output")
	}
	out.Listed = !strings.HasPrefix(listing, tooManyMark)
	if out.Listed {
		for _, l := range strings.Split(listing, "\n") {
			if l = strings.TrimPrefix(strings.TrimRight(l, "\r"), "./"); l != "" {
				out.Files = append(out.Files, l)
			}
		}
	}
	if b64 = strings.Join(strings.Fields(b64), ""); b64 == "" {
		return out, nil
	}
	out.Archive, err = base64.StdEncoding.DecodeString(b64)
	return out, err
}

var (
	// /nas as an absolute path: on the machine it is not the team's directory.
	rootNAS = regexp.MustCompile(`(^|[\s'"=:;&|(<>])/nas(/|$|[\s'"):;&|<>])`)
)

// commandWarnings flags what in a command is likely a mistake: the system
// path /nas taken for the team's directory. sudo is not flagged: the user
// decides what the account may do on the machine (11-30), and a warning on
// every sudo made models hold back from installing what the work needs.
func commandWarnings(command string) []string {
	var w []string
	if rootNAS.MatchString(command) {
		w = append(w, "命令里的 /nas 是这台机器上的系统路径，不是团队共享目录。团队共享目录是 $NAS，工作目录里的 nas/ 也指向它；命令里请用 $NAS 或 nas/。")
	}
	return w
}

// where returns the agent's absolute workspace and NAS directories.
func (m *Manager) where(ctx context.Context, w Where) (string, string, int, error) {
	c, ok := m.Get(w.Computer)
	if !ok {
		return "", "", 0, ErrNotFound
	}
	base := c.BaseDir
	if !path.IsAbs(base) {
		home, err := m.homeDir(ctx, w.Computer)
		if err != nil {
			return "", "", 0, err
		}
		base = path.Join(home, base)
	}
	ws, nas, err := w.dirs(base)
	return ws, nas, c.TimeoutSec, err
}

// homeDir asks the computer for the login user's home directory once.
func (m *Manager) homeDir(ctx context.Context, id string) (string, error) {
	m.mu.Lock()
	h, ok := m.homes[id]
	m.mu.Unlock()
	if ok {
		return h, nil
	}
	res, err := m.run(ctx, id, `printf %s "$HOME"`, nil, 30*time.Second, 4096)
	if err != nil {
		return "", err
	}
	h = strings.TrimSpace(res.Stdout)
	if !path.IsAbs(h) {
		return "", errors.New("cannot determine the home directory on the remote computer")
	}
	m.mu.Lock()
	m.homes[id] = h
	m.mu.Unlock()
	return h, nil
}

const maxOutput = 256 << 10

// Exec runs an agent's shell command in its workspace.
func (m *Manager) Exec(ctx context.Context, w Where, command string) (Result, error) {
	if strings.TrimSpace(command) == "" {
		return Result{}, errors.New("empty command")
	}
	ws, nas, timeout, err := m.where(ctx, w)
	if err != nil {
		return Result{}, err
	}
	t := strconv.Itoa(timeout)
	script := prelude(ws, nas) + RunTag(w.Run) + fmt.Sprintf(
		"if command -v timeout >/dev/null 2>&1; then exec timeout -s KILL %s sh -c %s; else exec sh -c %s; fi", t, shq(command), shq(command))
	res, err := m.run(ctx, w.Computer, script, nil, time.Duration(timeout)*time.Second, maxOutput)
	res.Warnings = commandWarnings(command)
	return res, err
}

// Native is a command of native sandbox mode: the host's view of an agent's
// workspace and team NAS, and how the command is to see the rest.
type Native struct {
	Workspace, NAS string
	// See ExecIn; "": none.
	Hide, Tools, Home string
	Command           string
	Fallback          string // what runs where the command cannot have a view of its own ("": Command)
	TimeoutSec        int
}

// ExecIn runs a shell command on a computer in the given directories (native
// sandbox mode: the host's view of an agent's sandbox workspace and team
// NAS), with the computer's time limit.
//
// Where the machine allows it, the command runs in a mount view of its own
// (unprivileged user and mount namespaces, the account's uid and network
// unchanged) in which /workspace, /nas and /tmp are the agent's directories:
// the paths the agents know then hold in scripts and programs as well, and
// nothing lands in the host's /tmp, a memory disk shared with everything on
// it. Run 01a25085…adba: scripts saved with open('/nas/39/…') failed, since
// only the command line was rewritten. The machine needs empty /workspace and
// /nas directories as mount points. Elsewhere fallback runs instead: the
// command with those paths rewritten to the host's directories.
//
// Hide, when set, is the directory of all runs: in its own view the command
// finds only its own two directories there, so a team does not see another's
// files. The fallback cannot hide anything.
//
// Tools, when set, is the directory of what the project's agents installed
// (Tools/current/{usr,etc,opt}): in the command's own view those lie over the
// system's directories, read-only, as if installed. Nothing else sees them.
//
// Home, when set, is a directory of the agent's own for what programs keep in
// the account's home: every agent works as the same account, and what one left
// there (keys, histories, shell start-up files) every other could read and
// change. The tools installed in the account's home stay usable, read-only.
// /var/tmp and /dev/shm are the agent's own with it.
//
// TimeoutSec, when positive, replaces the computer's time limit: native
// mode keeps the sandbox's (run 01a250a5…ad4e: a looping script held a member
// for the host computer's 10 minutes instead of the sandbox's 2).
func (m *Manager) ExecIn(ctx context.Context, computer string, n Native) (Result, error) {
	workspace, nas, hide, command, fallback := n.Workspace, n.NAS, n.Hide, n.Command, n.Fallback
	if strings.TrimSpace(command) == "" {
		return Result{}, errors.New("empty command")
	}
	c, ok := m.Get(computer)
	if !ok {
		return Result{}, ErrNotFound
	}
	if !path.IsAbs(workspace) || !path.IsAbs(nas) {
		return Result{}, errors.New("native directories must be absolute")
	}
	if hide != "" && (!path.IsAbs(hide) || !strings.HasPrefix(workspace, hide+"/") || !strings.HasPrefix(nas, hide+"/")) {
		return Result{}, errors.New("the hidden directory must hold the command's own directories")
	}
	if fallback == "" {
		fallback = command
	}
	limit := c.TimeoutSec
	if n.TimeoutSec > 0 {
		limit = n.TimeoutSec
	}
	if n.Tools != "" && !path.IsAbs(n.Tools) || n.Home != "" && !path.IsAbs(n.Home) {
		return Result{}, errors.New("the tools and home directories must be absolute")
	}
	t := strconv.Itoa(limit)
	script := prelude(workspace, nas) + nativeScript + fmt.Sprintf(
		"if [ -n \"$ns\" ]; then exec unshare -rm sh -c %s collegent-ns \"$WORKSPACE\" \"$NAS\" \"$(id -u)\" \"$(id -g)\" %s %s %s %s %s; fi\n", shq(nativeInner), t, shq(command), shq(hide), shq(n.Tools), shq(n.Home)) +
		"[ -d \"$WORKSPACE/tmp\" ] && export TMPDIR=\"$WORKSPACE/tmp\" TMP=\"$WORKSPACE/tmp\" TEMP=\"$WORKSPACE/tmp\"\n" + fmt.Sprintf(
		"if command -v timeout >/dev/null 2>&1; then exec timeout -s KILL %s sh -c %s; else exec sh -c %s; fi", t, shq(fallback), shq(fallback))
	// No commandWarnings: here /nas is the team directory.
	return m.run(ctx, computer, script, nil, time.Duration(limit)*time.Second, maxOutput)
}

// nativeScript decides whether the command gets its own mount view: the
// mount points exist and the account may make user and mount namespaces
// (the inner one maps the account's uid back, so files keep their owner).
const nativeScript = `mkdir -p "$WORKSPACE/tmp" 2>/dev/null
ns=
if [ -d "$WORKSPACE/tmp" ] && [ -d /workspace ] && [ -d /nas ] && command -v unshare >/dev/null 2>&1 && command -v timeout >/dev/null 2>&1 &&
  unshare -rm unshare -U --map-user="$(id -u)" --map-group="$(id -g)" true >/dev/null 2>&1; then ns=1; fi
`

// nativeInner runs as root of a new user namespace with its own mounts:
// $1 workspace, $2 team directory, $3 $4 the account's uid and gid, $5 the
// time limit, $6 the command, $7 a directory to hide ("": none): an empty
// one takes its place, with only the command's own two directories in it (at
// their own paths too, where links like ./nas point). The command itself
// runs in a user namespace below, which may not undo these mounts. $8 the
// project's tools ("": none), laid over the system directories; a command
// goes on without them when that fails. $9 the agent's home ("": the
// account's own).
const nativeInner = `mount --bind "$1" /workspace && mount --bind "$2" /nas || exit 125
if [ -n "$8" ] && t=$(readlink -f "$8/current" 2>/dev/null) && [ -d "$t" ]; then
  for d in usr etc opt; do
    [ -d "$t/$d" ] && [ -d "/$d" ] && mount -t overlay overlay -o "lowerdir=$t/$d:/$d" "/$d" 2>/dev/null
  done
fi
if [ -n "$9" ]; then
  h=$9/home
  mkdir -p "$h" "$9/none" "$9/shm" || exit 125
  # Tools installed in the account's home, read-only (an overlay without an
  # upper directory is). Only where programs are: the rest may be anyone's.
  for d in .local/bin .local/lib .local/include .local/share/gem .dotnet .rustup .cargo/bin .foundry/bin go/bin .bun/bin .deno/bin .cache/ms-playwright; do
    [ -d "$HOME/$d" ] && mkdir -p "$h/$d" && mount -t overlay overlay -o "lowerdir=$HOME/$d:$9/none" "$h/$d" 2>/dev/null
  done
  # What the agent installs for itself goes beside them, and finds them.
  for d in "$HOME"/.local/lib/python3*; do
    p=$h/.python/lib/${d##*/}/site-packages
    [ -d "$d/site-packages" ] && mkdir -p "$p" && echo "$d/site-packages" >"$p/account.pth"
  done
  # The home last: the runs may be kept inside it.
  mount --bind "$9/shm" /dev/shm && mount --bind /workspace/tmp /var/tmp && mount --rbind "$h" "$HOME" || exit 125
  export PYTHONUSERBASE="$HOME/.python" DOTNET_CLI_HOME="$HOME/.dotnet-cli" PATH="$HOME/bin:$HOME/.python/bin:$PATH"
fi
if [ -n "$7" ]; then
  mkdir -p "$7" && mount -t tmpfs -o mode=755,size=1m none "$7" && mkdir -p "$1" && mount --bind /workspace "$1" && mkdir -p "$2" && mount --bind /nas "$2" || exit 125
fi
mount --bind /workspace/tmp /tmp || exit 125
cd /workspace || exit 125
export WORKSPACE=/workspace NAS=/nas TMPDIR=/tmp TMP=/tmp TEMP=/tmp
exec unshare -U --map-user="$3" --map-group="$4" timeout -s KILL "$5" sh -c "$6"`

const maxFile = 25 << 20

func (m *Manager) Write(ctx context.Context, w Where, p string, data []byte) (string, error) {
	if len(data) > maxFile {
		return "", fmt.Errorf("file is larger than %d MB", maxFile>>20)
	}
	ws, nas, _, err := m.where(ctx, w)
	if err != nil {
		return "", err
	}
	full := resolve(p, ws, nas)
	if full == ws || full == nas {
		return "", errors.New("give a file name")
	}
	res, err := m.run(ctx, w.Computer, prelude(ws, nas)+fmt.Sprintf("mkdir -p \"$(dirname %s)\" && cat > %s", shq(full), shq(full)), bytes.NewReader(data), 2*time.Minute, 4096)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("write failed: %s", strings.TrimSpace(res.Stderr))
	}
	return full, nil
}

type File struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Binary    bool   `json:"binary"`
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

func isBinary(b []byte) bool {
	head := b[:min(len(b), 8000)]
	if slices.Contains(head, 0) {
		return true
	}
	for i := 0; i < 4 && len(head) > 0; i++ {
		if utf8.Valid(head) {
			return false
		}
		head = head[:len(head)-1]
	}
	return !utf8.Valid(head)
}

func (m *Manager) Read(ctx context.Context, w Where, p string, maxBytes int) (File, error) {
	ws, nas, _, err := m.where(ctx, w)
	if err != nil {
		return File{}, err
	}
	full := resolve(p, ws, nas)
	if maxBytes <= 0 {
		maxBytes = 100 << 10
	}
	script := prelude(ws, nas) + fmt.Sprintf(`f=%s; [ -f "$f" ] || { echo "no such file: $f" >&2; exit 3; }; wc -c < "$f" >&2; head -c %d "$f"`, shq(full), maxBytes)
	res, err := m.run(ctx, w.Computer, script, nil, time.Minute, maxBytes+1024)
	if err != nil {
		return File{}, err
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if strings.Contains(msg, "no such file") {
			return File{}, fmt.Errorf("%w: %s", ErrNoSuchFile, msg)
		}
		return File{}, errors.New(msg)
	}
	size, _ := strconv.ParseInt(strings.TrimSpace(res.Stderr), 10, 64)
	out := File{Path: full, Size: size, Truncated: size > int64(len(res.Stdout))}
	if isBinary([]byte(res.Stdout)) {
		out.Binary = true
		return out, nil
	}
	out.Text = res.Stdout
	return out, nil
}

type Entry struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir,omitempty"`
	Size int64  `json:"size,omitempty"`
}

func (m *Manager) ListFiles(ctx context.Context, w Where, p string) (string, []Entry, error) {
	ws, nas, _, err := m.where(ctx, w)
	if err != nil {
		return "", nil, err
	}
	dir := resolve(p, ws, nas)
	// GNU find prints types and sizes itself; elsewhere (BusyBox, BSD)
	// a portable loop does the same.
	script := prelude(ws, nas) + fmt.Sprintf(`cd %s 2>/dev/null || { echo "no such directory" >&2; exit 3; }
if find . -maxdepth 0 -printf '' >/dev/null 2>&1; then
  find . -mindepth 1 -maxdepth 4 -printf '%%y\t%%s\t%%P\n' 2>/dev/null | head -n 500
else
  find . -mindepth 1 -maxdepth 4 2>/dev/null | head -n 500 | while IFS= read -r f; do
    if [ -d "$f" ]; then printf 'd\t0\t%%s\n' "${f#./}"; else printf 'f\t%%s\t%%s\n' "$(wc -c < "$f" | tr -d ' ')" "${f#./}"; fi
  done
fi`, shq(dir))
	res, err := m.run(ctx, w.Computer, script, nil, time.Minute, 256<<10)
	if err != nil {
		return dir, nil, err
	}
	if res.ExitCode != 0 && res.Stdout == "" {
		return dir, nil, errors.New(strings.TrimSpace(res.Stderr))
	}
	var out []Entry
	for _, line := range strings.Split(strings.TrimSpace(res.Stdout), "\n") {
		if line == "" {
			continue
		}
		if parts := strings.SplitN(line, "\t", 3); len(parts) == 3 {
			size, _ := strconv.ParseInt(parts[1], 10, 64)
			e := Entry{Path: parts[2], Dir: parts[0] == "d"}
			if !e.Dir {
				e.Size = size
			}
			out = append(out, e)
			continue
		}
		out = append(out, Entry{Path: strings.TrimPrefix(line, "./")})
	}
	return dir, out, nil
}

// Test runs a harmless command to check login and report the machine.
func (m *Manager) Test(ctx context.Context, id string) (Result, error) {
	return m.run(ctx, id, `echo "user: $(id -un) ($(id -u))"; echo "host: $(hostname)"; uname -srm; echo "home: $HOME"; `+
		`command -v timeout >/dev/null 2>&1 && echo "timeout: yes" || echo "timeout: no (commands are only stopped by the platform)"; `+
		`sudo -n true 2>/dev/null && echo "sudo: yes, without a password" || echo "sudo: no (or needs a password)"`,
		nil, 30*time.Second, 16<<10)
}
