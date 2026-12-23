package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/minbx/collegent/internal/kb"
)

// Errors returned to callers (and relayed to agents).
var (
	ErrInvalid  = errors.New("invalid request")
	ErrDenied   = errors.New("not allowed")
	ErrNotFound = errors.New("no such file or directory")
	ErrBusy     = errors.New("all sandboxes are busy; try again later")
)

const (
	agentUID    = 1000
	idleTimeout = 15 * time.Minute
	maxOutput   = 256 << 10 // bytes captured per stream
	maxTreeSize = 3000
	// The old project name stays: containers already running carry these labels.
	labelVolume = "multiagent.sandbox.volume"
	labelRun    = "multiagent.sandbox.run"
	labelAgent  = "multiagent.sandbox.agent"
)

type Config struct {
	DataRoot string // where the shared volume is mounted, e.g. /data
	Socket   string // Docker socket
	Image    string // sandbox runtime image
	Mode     string // auto | runsc | runc (see NewManager)
	Log      *slog.Logger
}

// How agents get a computer. One choice, because "where do commands run"
// and "how isolated are they" are the same decision.
const (
	ModeAuto  = "auto"  // containers (gVisor when installed); an error when Docker is unusable
	ModeRunsc = "runsc" // containers under gVisor
	ModeRunc  = "runc"  // plain containers
)

// ValidMode reports whether m is one of the three.
func ValidMode(m string) bool {
	switch m {
	case ModeAuto, ModeRunsc, ModeRunc:
		return true
	}
	return false
}

type box struct {
	id       string
	image    string
	run      string
	agent    string
	lastUsed time.Time
	busy     int
}

// Manager owns the sandbox containers and the files behind them.
type Manager struct {
	cfg     Config
	d       *docker
	volume  string // name of the Docker volume mounted at DataRoot
	runtime string

	mu       sync.Mutex
	boxes    map[string]*box          // run/agent
	creating map[string]chan struct{} // run/agent whose container is being created; closed when done
	pending  int
	freed    chan struct{}
	images   map[string]string // project → its image with tools, "" when it has none (tools.go)
	toolsMu  sync.Mutex
}

// NewManager prepares the sandbox backend for one mode (see newManagerFor).
func NewManager(ctx context.Context, cfg Config) (*Manager, error) {
	return newManagerFor(ctx, cfg, cfg.Mode)
}

// newManagerFor builds the backend for mode. Agents' commands always run in
// containers (gVisor, no network, quotas):
//
//	auto    gVisor when installed, plain containers otherwise
//	runsc   containers under gVisor (an error if gVisor is missing)
//	runc    plain containers (an error if Docker is missing)
//
// There is no mode without containers: a pruned image or a Docker hiccup is
// an error, never a quiet move of agents' commands onto the host.
func newManagerFor(ctx context.Context, cfg Config, mode string) (*Manager, error) {
	m := &Manager{cfg: cfg, d: newDocker(cfg.Socket), boxes: map[string]*box{}, creating: map[string]chan struct{}{}, freed: make(chan struct{}, 1)}
	m.cfg.Mode = mode
	switch mode {
	case ModeRunsc, ModeRunc:
		return m.startDocker(ctx)
	case ModeAuto, "":
		// A missing image is reported by Status (as in runc mode).
		dm, err := m.startDocker(ctx)
		if err != nil {
			return nil, fmt.Errorf("containers are not usable here: %w", err)
		}
		return dm, nil
	}
	return nil, fmt.Errorf("sandbox mode %q is not one of auto, runsc, runc", cfg.Mode)
}

// startDocker uses one container per agent and run.
func (m *Manager) startDocker(ctx context.Context) (*Manager, error) {
	cfg := m.cfg
	self, err := m.d.inspect(ctx, os.Getenv("HOSTNAME"))
	if err != nil {
		return nil, fmt.Errorf("inspect own container (is the Docker socket mounted?): %w", err)
	}
	for _, mp := range self.Mounts {
		if mp.Type == "volume" && mp.Destination == cfg.DataRoot {
			m.volume = mp.Name
		}
	}
	if m.volume == "" {
		return nil, fmt.Errorf("no Docker volume is mounted at %s", cfg.DataRoot)
	}
	inf, err := m.d.info(ctx)
	if err != nil {
		return nil, err
	}
	_, hasRunsc := inf.Runtimes["runsc"]
	switch {
	case m.cfg.Mode == ModeRunc:
		m.runtime = "runc"
	case m.cfg.Mode == ModeRunsc && !hasRunsc:
		return nil, errors.New("sandbox mode is runsc but gVisor (runsc) is not installed in Docker")
	case m.cfg.Mode == ModeRunsc || hasRunsc:
		m.runtime = "runsc"
	default:
		m.runtime = "runc"
		cfg.Log.Warn("gVisor (runsc) is not installed; sandboxes use the default runtime with weaker isolation")
	}
	old, err := m.d.list(ctx, labelVolume+"="+m.volume)
	if err != nil {
		return nil, err
	}
	for _, c := range old {
		_ = m.d.remove(ctx, c.ID)
	}
	if len(old) > 0 {
		cfg.Log.Info("removed leftover sandboxes", "count", len(old))
	}
	m.pruneTools(ctx)
	go m.reap()
	return m, nil
}

func (m *Manager) Status(ctx context.Context) Status {
	ok, err := m.d.imageExists(ctx, m.cfg.Image)
	m.mu.Lock()
	active := len(m.boxes)
	m.mu.Unlock()
	st := Status{Available: err == nil && ok, Runtime: m.runtime, GVisor: m.runtime == "runsc", Image: m.cfg.Image, ImageOK: ok, Active: active}
	if err != nil {
		st.Error = err.Error()
	} else if !ok {
		st.Error = "沙箱镜像不存在，请运行 docker compose build sandbox-image"
	}
	return st
}

// ---- identity and paths ----

var (
	runPattern   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	agentPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
)

func validRun(run string) error {
	if !runPattern.MatchString(run) {
		return fmt.Errorf("%w: bad run id", ErrInvalid)
	}
	return nil
}

func (w Who) validate() error {
	if err := validRun(w.Run); err != nil {
		return err
	}
	if !agentPattern.MatchString(w.Agent) {
		return fmt.Errorf("%w: bad agent id", ErrInvalid)
	}
	switch w.Access {
	case AccessMember, AccessSolo, AccessNASRead:
		return nil
	}
	return fmt.Errorf("%w: bad access", ErrInvalid)
}

func (m *Manager) runDir(run string) string { return filepath.Join(m.cfg.DataRoot, "runs", run) }
func (m *Manager) agentDir(w Who) string {
	return filepath.Join(m.runDir(w.Run), "agents", w.Agent)
}
func (m *Manager) nasDir(run string) string { return filepath.Join(m.runDir(run), "nas") }

// ensureDir creates dir (owned by the agent user) if needed.
func ensureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return chownPath(dir)
}

// scope maps an agent-visible path (/workspace/x, x, /nas/x) to the
// directory it lives in, the path inside it and whether it is writable.
type scope struct {
	root     string
	rel      string
	writable bool
	display  string // as the agent sees it
}

func (m *Manager) resolve(w Who, p string) (scope, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	isNAS := p == "/nas" || p == "nas" || strings.HasPrefix(p, "/nas/") || strings.HasPrefix(p, "nas/")
	if isNAS {
		p = strings.TrimPrefix(strings.TrimPrefix(p, "/"), "nas")
	} else {
		p = strings.TrimPrefix(p, "/")
		if p == "workspace" || strings.HasPrefix(p, "workspace/") {
			p = strings.TrimPrefix(p, "workspace")
		}
	}
	rel := strings.TrimPrefix(path.Clean("/"+p), "/")
	if rel == "" {
		rel = "."
	}
	switch {
	case isNAS && w.Access == AccessSolo:
		return scope{}, fmt.Errorf("%w: a single researcher has no team NAS", ErrDenied)
	case isNAS:
		return scope{root: m.nasDir(w.Run), rel: rel, writable: w.Access == AccessMember, display: "/nas/" + strings.TrimPrefix(rel, ".")}, nil
	case w.Access == AccessNASRead:
		return scope{}, fmt.Errorf("%w: the team leader can only read the team NAS (/nas)", ErrDenied)
	}
	return scope{root: m.agentDir(w), rel: rel, writable: true, display: "/workspace/" + strings.TrimPrefix(rel, ".")}, nil
}

func (m *Manager) prepare(w Who) error {
	if w.Access != AccessNASRead {
		if err := ensureDir(m.agentDir(w)); err != nil {
			return err
		}
	}
	if w.Home {
		if err := ensureDir(filepath.Join(m.runDir(w.Run), HomesDir, w.Agent)); err != nil {
			return err
		}
	}
	if w.Access != AccessSolo {
		return ensureDir(m.nasDir(w.Run))
	}
	return nil
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// ---- containers ----

func (m *Manager) key(w Who) string { return w.Run + "/" + w.Agent }

// acquire returns the agent's running container, creating it when needed
// (waiting for a free slot if the limit is reached). One call creates it;
// others for the same agent wait for that and use it: two creating at once
// collided on the container's name, and the second removed the first's
// container as a leftover (run 01a24e59…2232: an agent's two first commands
// sent together).
func (m *Manager) acquire(ctx context.Context, w Who, lim Limits) (*box, error) {
	deadline := time.Now().Add(2 * time.Minute)
	k := m.key(w)
	for {
		m.mu.Lock()
		if b, ok := m.boxes[k]; ok {
			b.busy++
			b.lastUsed = time.Now()
			m.mu.Unlock()
			return b, nil
		}
		if ch, ok := m.creating[k]; ok {
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-ch: // created (or failed: then this call tries itself)
			}
			continue
		}
		if len(m.boxes)+m.pending < max(1, lim.MaxContainers) {
			m.pending++
			ch := make(chan struct{})
			m.creating[k] = ch
			m.mu.Unlock()
			b, err := m.create(ctx, w, lim)
			m.mu.Lock()
			m.pending--
			delete(m.creating, k)
			close(ch)
			if err == nil {
				b.busy++
				m.boxes[k] = b
			}
			m.mu.Unlock()
			m.signal()
			return b, err
		}
		m.mu.Unlock()
		if time.Now().After(deadline) {
			return nil, ErrBusy
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-m.freed:
		case <-time.After(2 * time.Second):
		}
	}
}

func (m *Manager) release(b *box) {
	m.mu.Lock()
	b.busy--
	b.lastUsed = time.Now()
	m.mu.Unlock()
}

func (m *Manager) signal() {
	select {
	case m.freed <- struct{}{}:
	default:
	}
}

func (m *Manager) create(ctx context.Context, w Who, lim Limits) (*box, error) {
	if err := m.prepare(w); err != nil {
		return nil, err
	}
	rel := func(dir string) string {
		r, _ := filepath.Rel(m.cfg.DataRoot, dir)
		return r
	}
	mounts := []map[string]any{{
		"Type": "volume", "Source": m.volume, "Target": "/workspace",
		"VolumeOptions": map[string]any{"Subpath": rel(m.agentDir(w))},
	}}
	if w.Access == AccessMember {
		mounts = append(mounts, map[string]any{
			"Type": "volume", "Source": m.volume, "Target": "/nas",
			"VolumeOptions": map[string]any{"Subpath": rel(m.nasDir(w.Run))},
		})
	}
	mem := int64(max(256, lim.MemoryMB)) << 20
	image := m.imageFor(ctx, w.Project)
	spec := map[string]any{
		"Image":           image,
		"User":            fmt.Sprintf("%d:%d", agentUID, agentUID),
		"WorkingDir":      "/workspace",
		"Cmd":             []string{"sleep", "infinity"},
		"Env":             []string{"HOME=/tmp", "MPLCONFIGDIR=/tmp/matplotlib", "PYTHONDONTWRITEBYTECODE=1"},
		"NetworkDisabled": true,
		"Labels":          map[string]string{labelVolume: m.volume, labelRun: w.Run, labelAgent: w.Agent},
		"HostConfig": map[string]any{
			"Runtime":        m.runtime,
			"NetworkMode":    "none",
			"ReadonlyRootfs": true,
			"Tmpfs":          map[string]string{"/tmp": "rw,nosuid,nodev,size=256m,mode=1777"},
			"CapDrop":        []string{"ALL"},
			"SecurityOpt":    []string{"no-new-privileges"},
			"PidsLimit":      256,
			"Memory":         mem,
			"MemorySwap":     mem,
			"NanoCpus":       int64(max(1, lim.CPUs)) * 1_000_000_000,
			"Mounts":         mounts,
		},
	}
	name := fmt.Sprintf("ma-sbx-%s-%s-%s", shortHash(m.volume), w.Run[len(w.Run)-12:], w.Agent)
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	id, err := m.d.create(cctx, name, spec)
	var ae *apiError
	if errors.As(err, &ae) && ae.Status == 409 { // left over from a crash
		_ = m.d.remove(cctx, name)
		id, err = m.d.create(cctx, name, spec)
	}
	if isNotFound(err) && image != m.cfg.Image { // the project's image was deleted
		m.setImage(w.Project, "")
		image, spec["Image"] = m.cfg.Image, m.cfg.Image
		id, err = m.d.create(cctx, name, spec)
	}
	if err != nil {
		return nil, fmt.Errorf("create sandbox: %w", err)
	}
	if err := m.d.start(cctx, id); err != nil {
		_ = m.d.remove(context.Background(), id)
		return nil, fmt.Errorf("start sandbox: %w", err)
	}
	m.cfg.Log.Info("sandbox started", "run", w.Run, "agent", w.Agent, "runtime", m.runtime)
	return &box{id: id, image: image, run: w.Run, agent: w.Agent, lastUsed: time.Now()}, nil
}

func shortHash(s string) string {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h = (h ^ uint32(s[i])) * 16777619
	}
	return strconv.FormatUint(uint64(h), 36)
}

// Exec runs a shell command in the agent's sandbox.
func (m *Manager) Exec(ctx context.Context, r ExecRequest) (ExecResult, error) {
	if err := r.validate(); err != nil {
		return ExecResult{}, err
	}
	if r.Access == AccessNASRead {
		return ExecResult{}, fmt.Errorf("%w: the team leader cannot run commands", ErrDenied)
	}
	if strings.TrimSpace(r.Command) == "" {
		return ExecResult{}, fmt.Errorf("%w: empty command", ErrInvalid)
	}
	b, err := m.acquire(ctx, r.Who, r.Limits)
	if err != nil {
		return ExecResult{}, err
	}
	defer m.release(b)
	timeout := min(max(5, r.Limits.TimeoutSec), 1800)
	script := r.Command
	if r.Limits.DiskMB > 0 { // 0: no storage limit
		script = fmt.Sprintf("ulimit -f %d 2>/dev/null; %s", r.Limits.DiskMB*2048, r.Command) // 512-byte blocks
	}
	cmd := []string{"timeout", "-s", "KILL", strconv.Itoa(timeout), "sh", "-c", script}
	ectx, cancel := context.WithTimeout(ctx, time.Duration(timeout+20)*time.Second)
	defer cancel()
	start := time.Now()
	res, err := m.d.exec(ectx, b.id, cmd, fmt.Sprintf("%d:%d", agentUID, agentUID), "/workspace", maxOutput)
	took := time.Since(start)
	if err != nil {
		return ExecResult{}, fmt.Errorf("run command: %w", err)
	}
	out := ExecResult{
		ExitCode: res.ExitCode, Stdout: clean(res.Stdout), Stderr: clean(res.Stderr), Truncated: res.Truncated,
		DurationMS: took.Milliseconds(), Runtime: m.runtime,
	}
	out.TimedOut = res.ExitCode == 137 && took >= time.Duration(timeout)*time.Second
	if used := dirSize(m.agentDir(r.Who)); r.Limits.DiskMB > 0 && used > int64(r.Limits.DiskMB)<<20 {
		out.Warning = fmt.Sprintf("/workspace uses %d MB, over the %d MB limit; delete files you no longer need — new files will be refused", used>>20, r.Limits.DiskMB)
	}
	return out, nil
}

func clean(b []byte) string { return strings.ToValidUTF8(string(b), "�") }

// Release stops the containers of a run; its files are kept.
// Purge stops the run's sandboxes and deletes its directory (every agent's
// /workspace and the team /nas). Used when the run was deleted with its
// project; the run ID is checked first, so it can only ever name a directory
// under runs/.
func (m *Manager) Purge(ctx context.Context, run string) error {
	if err := m.Release(ctx, run); err != nil {
		return err
	}
	if m.d != nil { // a project with tools: their image too
		if err := m.dropTools(ctx, run); err != nil {
			m.cfg.Log.Warn("remove a project's image", "id", run, "err", err)
		}
	}
	return os.RemoveAll(m.runDir(run))
}

func (m *Manager) Release(ctx context.Context, run string) error {
	if err := validRun(run); err != nil {
		return err
	}
	m.mu.Lock()
	var ids []string
	for k, b := range m.boxes {
		if b.run == run {
			ids = append(ids, b.id)
			delete(m.boxes, k)
		}
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.d.remove(ctx, id)
	}
	// Containers this instance does not know about (e.g. after a restart).
	if left, err := m.d.list(ctx, labelVolume+"="+m.volume, labelRun+"="+run); err == nil {
		for _, c := range left {
			_ = m.d.remove(ctx, c.ID)
		}
	}
	m.signal()
	return nil
}

func (m *Manager) reap() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for range t.C {
		m.mu.Lock()
		var idle []*box
		for k, b := range m.boxes {
			if b.busy == 0 && time.Since(b.lastUsed) > idleTimeout {
				idle = append(idle, b)
				delete(m.boxes, k)
			}
		}
		m.mu.Unlock()
		for _, b := range idle {
			_ = m.d.remove(context.Background(), b.id)
			m.cfg.Log.Info("idle sandbox removed", "run", b.run, "agent", b.agent)
		}
		if len(idle) > 0 {
			m.signal()
		}
	}
}

// ---- files ----

func openRoot(dir string) (*os.Root, error) {
	r, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return r, err
}

func mapFSErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case errors.Is(err, fs.ErrPermission):
		return ErrDenied
	case strings.Contains(err.Error(), "path escapes"):
		return fmt.Errorf("%w: symbolic links that point outside your directories are not followed", ErrDenied)
	}
	return err
}

func isBinary(b []byte) bool {
	head := b[:min(len(b), 8000)]
	if slices.Contains(head, 0) {
		return true
	}
	// Allow a multi-byte character cut off at the end of the sample.
	for i := 0; i < 4 && len(head) > 0; i++ {
		if utf8.Valid(head) {
			return false
		}
		head = head[:len(head)-1]
	}
	return !utf8.Valid(head)
}

func (m *Manager) Read(_ context.Context, r ReadRequest) (ReadResult, error) {
	if err := r.validate(); err != nil {
		return ReadResult{}, err
	}
	sc, err := m.resolve(r.Who, r.Path)
	if err != nil {
		return ReadResult{}, err
	}
	root, err := openRoot(sc.root)
	if err != nil {
		return ReadResult{}, err
	}
	defer root.Close()
	f, err := root.Open(sc.rel)
	if err != nil {
		return ReadResult{}, mapFSErr(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ReadResult{}, err
	}
	if st.IsDir() {
		return ReadResult{}, fmt.Errorf("%w: %s is a directory; list it instead", ErrInvalid, sc.display)
	}
	maxBytes := r.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 100 << 10
	}
	if r.Raw && st.Size() > int64(maxBytes) {
		return ReadResult{}, fmt.Errorf("%w: %s is %d bytes, more than %d", ErrInvalid, sc.display, st.Size(), maxBytes)
	}
	buf, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)))
	if err != nil {
		return ReadResult{}, err
	}
	out := ReadResult{Path: sc.display, Size: st.Size(), Truncated: st.Size() > int64(len(buf))}
	if r.Raw {
		out.Data, out.Binary = buf, isBinary(buf)
		return out, nil
	}
	if isBinary(buf) {
		out.Binary = true
		return out, nil
	}
	out.Text = strings.ToValidUTF8(string(buf), "")
	return out, nil
}

// mkdirs creates the parent directories of rel inside root, owned by the
// agent user. Every step goes through the root, so symlinks cannot lead
// outside it.
func mkdirs(root *os.Root, rel string) error {
	dir := path.Dir(rel)
	if dir == "." {
		return nil
	}
	cur := ""
	for _, part := range strings.Split(dir, "/") {
		cur = path.Join(cur, part)
		if err := root.Mkdir(cur, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return mapFSErr(err)
		}
		d, err := root.Open(cur)
		if err != nil {
			return mapFSErr(err)
		}
		_ = chownFile(d)
		d.Close()
	}
	return nil
}

// maxUnlimitedCopy bounds a file copied from another run's NAS when
// there is no storage limit (DiskMB 0).
const maxUnlimitedCopy = 1 << 30

func (m *Manager) Write(_ context.Context, r WriteRequest) (string, error) {
	if err := r.validate(); err != nil {
		return "", err
	}
	sc, err := m.resolve(r.Who, r.Path)
	if err != nil {
		return "", err
	}
	if !sc.writable {
		return "", fmt.Errorf("%w: %s is read-only for you", ErrDenied, sc.display)
	}
	if sc.rel == "." {
		return "", fmt.Errorf("%w: give a file name", ErrInvalid)
	}
	if err := m.prepare(r.Who); err != nil {
		return "", err
	}
	if lim := int64(r.Limits.DiskMB) << 20; lim > 0 && dirSize(sc.root)+int64(len(r.Data)) > lim {
		return "", fmt.Errorf("%w: this would exceed the %d MB storage limit; delete files first", ErrDenied, r.Limits.DiskMB)
	}
	root, err := openRoot(sc.root)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := mkdirs(root, sc.rel); err != nil {
		return "", err
	}
	f, err := root.OpenFile(sc.rel, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return "", mapFSErr(err)
	}
	defer f.Close()
	if _, err := f.Write(r.Data); err != nil {
		return "", err
	}
	_ = chownFile(f)
	return sc.display, nil
}

// Delete removes one file from the team NAS (a remote computer's copy of
// it was deleted or moved away). A file that is not there is not an error.
func (m *Manager) Delete(_ context.Context, r DeleteRequest) error {
	if err := r.Who.validate(); err != nil {
		return err
	}
	sc, err := m.resolve(r.Who, r.Path)
	if err != nil {
		return err
	}
	if !sc.writable || !strings.HasPrefix(sc.display, "/nas/") {
		return fmt.Errorf("%w: only files on the team NAS can be deleted", ErrDenied)
	}
	if sc.rel == "." {
		return fmt.Errorf("%w: give a file name", ErrInvalid)
	}
	root, err := openRoot(sc.root)
	if err != nil {
		return err
	}
	defer root.Close()
	st, err := root.Lstat(sc.rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return mapFSErr(err)
	case st.IsDir():
		return fmt.Errorf("%w: %s is a directory", ErrInvalid, sc.display)
	}
	if err := root.Remove(sc.rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return mapFSErr(err)
	}
	// Directories left empty go too, up to the NAS itself.
	for dir := path.Dir(sc.rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
		if root.Remove(dir) != nil {
			break // not empty (or not removable): stop
		}
	}
	return nil
}

func (m *Manager) List(_ context.Context, r ListRequest) ([]Entry, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	sc, err := m.resolve(r.Who, r.Path)
	if err != nil {
		return nil, err
	}
	if err := m.prepare(r.Who); err != nil {
		return nil, err
	}
	root, err := openRoot(sc.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	base := strings.TrimSuffix(sc.display, "/")
	return walk(root.FS(), sc.rel, 500, "", func(p string) string { return base + "/" + strings.TrimPrefix(p, sc.rel+"/") })
}

// walk lists what is under start; skip is a directory to leave out.
func walk(fsys fs.FS, start string, limit int, skip string, name func(string) string) ([]Entry, error) {
	out := []Entry{}
	err := fs.WalkDir(fsys, start, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == start {
				return mapFSErr(err)
			}
			return nil
		}
		if p == start {
			return nil
		}
		if skip != "" && p == skip && d.IsDir() {
			return fs.SkipDir
		}
		if len(out) >= limit {
			return fs.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		out = append(out, Entry{Path: name(p), Dir: d.IsDir(), Size: info.Size(), Modified: info.ModTime()})
		return nil
	})
	return out, err
}

// Tree lists every file of a run (agents' workspaces and the team NAS)
// for the web UI.
func (m *Manager) Tree(_ context.Context, run string) ([]Entry, error) {
	if err := validRun(run); err != nil {
		return nil, err
	}
	root, err := openRoot(m.runDir(run))
	if errors.Is(err, ErrNotFound) {
		return []Entry{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return walk(root.FS(), ".", maxTreeSize, HomesDir, func(p string) string { return p })
}

// Open opens a file of a run for download (path as returned by Tree).
func (m *Manager) Open(run, p string) (*os.File, os.FileInfo, error) {
	if err := validRun(run); err != nil {
		return nil, nil, err
	}
	root, err := openRoot(m.runDir(run))
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	f, err := root.Open(strings.TrimPrefix(path.Clean("/"+p), "/"))
	if err != nil {
		return nil, nil, mapFSErr(err)
	}
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		f.Close()
		return nil, nil, ErrNotFound
	}
	return f, st, nil
}

var textExt = map[string]bool{
	".txt": true, ".md": true, ".csv": true, ".tsv": true, ".json": true, ".py": true, ".html": true, ".htm": true,
	".xml": true, ".yaml": true, ".yml": true, ".log": true, ".sql": true, ".r": true, ".ipynb": true,
}

// Search looks through the team NAS files of the given runs: file names
// and the text of text files.
func (m *Manager) Search(_ context.Context, r SearchRequest) ([]SearchHit, error) {
	var hits []SearchHit
	for _, run := range r.Runs {
		if validRun(run) != nil {
			continue
		}
		root, err := openRoot(m.nasDir(run))
		if err != nil {
			continue
		}
		fsys := root.FS()
		_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			nameScore, _ := kb.Match(r.Query, p)
			score, ex := nameScore, ""
			if textExt[strings.ToLower(path.Ext(p))] {
				if info, err := d.Info(); err == nil && info.Size() < 1<<20 {
					if b, err := fs.ReadFile(fsys, p); err == nil && !isBinary(b) {
						if s, e := kb.Match(r.Query, string(b)); s > score {
							score, ex = s, e
						}
					}
				}
			}
			if score >= 1.0/3 {
				hits = append(hits, SearchHit{Run: run, Path: "/nas/" + p, Score: score, Excerpt: ex})
			}
			return nil
		})
		root.Close()
	}
	slices.SortStableFunc(hits, func(a, b SearchHit) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		}
		return 0
	})
	limit := r.Limit
	if limit <= 0 {
		limit = 8
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

// Import copies a file from another run's team NAS into the agent's
// /workspace/kb/.
func (m *Manager) Import(ctx context.Context, r ImportRequest) (string, error) {
	if err := r.validate(); err != nil {
		return "", err
	}
	if err := validRun(r.FromRun); err != nil {
		return "", err
	}
	root, err := openRoot(m.nasDir(r.FromRun))
	if err != nil {
		return "", err
	}
	defer root.Close()
	rel := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(strings.TrimPrefix(r.Path, "/"), "nas")), "/")
	f, err := root.Open(rel)
	if err != nil {
		return "", mapFSErr(err)
	}
	defer f.Close()
	// The file is read into memory, so even without a storage limit it
	// stays under maxUnlimitedCopy.
	limit := int64(maxUnlimitedCopy)
	if r.Limits.DiskMB > 0 {
		limit = int64(r.Limits.DiskMB) << 20
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > limit {
		return "", fmt.Errorf("%w: file is larger than the storage limit", ErrDenied)
	}
	to := r.To
	if to == "" {
		to = "/workspace/kb/" + path.Base(rel)
	}
	return m.Write(ctx, WriteRequest{Who: r.Who, Limits: r.Limits, Path: to, Data: data})
}

// maxCopyNAS caps how much one CopyNAS moves.
const maxCopyNAS = 2 << 30

// CopyNAS copies the team NAS of run from into run to's NAS, so a run can
// carry on from an earlier one's files. Only regular files and folders
// are copied; links are skipped so nothing outside the NAS can be reached.
func (m *Manager) CopyNAS(_ context.Context, from, to string) (int, error) {
	if err := validRun(from); err != nil {
		return 0, err
	}
	if err := validRun(to); err != nil {
		return 0, err
	}
	src := m.nasDir(from)
	if _, err := os.Stat(src); errors.Is(err, fs.ErrNotExist) {
		return 0, nil // the earlier run left nothing
	}
	dst := m.nasDir(to)
	if err := ensureDir(m.runDir(to)); err != nil {
		return 0, err
	}
	if err := ensureDir(dst); err != nil {
		return 0, err
	}
	root, err := os.OpenRoot(dst)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	var n int
	var total int64
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil || rel == "." {
			return err
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			return nil
		case d.IsDir():
			if err := root.Mkdir(rel, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			return chownUnder(root, rel)
		case !d.Type().IsRegular():
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if total += info.Size(); total > maxCopyNAS {
			return fmt.Errorf("%w: the earlier NAS is larger than %d GB", ErrDenied, maxCopyNAS>>30)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := root.OpenFile(rel, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		if err := out.Close(); err != nil {
			return err
		}
		n++
		return chownUnder(root, rel)
	})
	return n, err
}
