package sandbox

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Tools a project's agents installed. Agents' containers have no network,
// no root and a read-only system, so the packages are installed in a
// container of its own, made from the sandbox image with a network, and that
// becomes the project's image: its agents' computers start from it. Whatever
// the machine under Docker is (any Linux, Windows, macOS), it works the same.

//go:embed assets/archive.sh
var ArchiveScript string

//go:embed assets/install.sh
var installScript string

// ToolsRequest installs packages for a project, or (Packages empty) makes
// its image anew without some that were removed.
type ToolsRequest struct {
	Project string `json:"project"`
	// Who asked: its container is given up, so its next command has them.
	Run   string `json:"run,omitempty"`
	Agent string `json:"agent,omitempty"`
	// Packages are the new ones, All everything the project is to have.
	Packages []string `json:"packages,omitempty"`
	All      []string `json:"all,omitempty"`
	MaxBytes int64    `json:"max_bytes"`
}

// ToolsResult is what the install script said (lines starting with @).
type ToolsResult struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	TimedOut bool   `json:"timed_out,omitempty"`
}

var packageName = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{1,99}$`)

const (
	labelTools = "collegent.sandbox.tools" // on a project's image: the volume it belongs to
	labelBase  = "collegent.sandbox.base"  // the sandbox image it was made from
	labelDepth = "collegent.sandbox.depth" // how many installs lie on that
	// maxDepth: after this many the image is made anew from the sandbox
	// image (Docker allows 127 layers).
	maxDepth       = 25
	installTimeout = 10 * time.Minute
)

func (m *Manager) toolsTag(project string) string {
	return "collegent-tools-" + shortHash(m.volume) + ":" + project
}

type imageJSON struct {
	ID     string `json:"Id"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
}

func (d *docker) image(ctx context.Context, name string) (imageJSON, error) {
	var im imageJSON
	return im, d.do(ctx, http.MethodGet, "/images/"+url.PathEscape(name)+"/json", nil, &im)
}

func (d *docker) commit(ctx context.Context, container, tag string, labels map[string]string) (string, error) {
	repo, t, _ := strings.Cut(tag, ":")
	var out struct {
		ID string `json:"Id"`
	}
	return out.ID, d.do(ctx, http.MethodPost, "/commit?"+url.Values{"container": {container}, "repo": {repo}, "tag": {t}}.Encode(), map[string]any{"Labels": labels}, &out)
}

func (d *docker) removeImage(ctx context.Context, name string) error {
	err := d.do(ctx, http.MethodDelete, "/images/"+url.PathEscape(name), nil, nil)
	if isNotFound(err) {
		return nil
	}
	return err
}

// imageFor is the image a project's containers start from.
func (m *Manager) imageFor(ctx context.Context, project string) string {
	if project == "" || !runPattern.MatchString(project) {
		return m.cfg.Image
	}
	m.mu.Lock()
	id, ok := m.images[project]
	m.mu.Unlock()
	if !ok {
		im, err := m.d.image(ctx, m.toolsTag(project))
		if err != nil && !isNotFound(err) {
			return m.cfg.Image // ask again next time
		}
		id = im.ID
		m.setImage(project, id)
	}
	if id == "" {
		return m.cfg.Image
	}
	return id
}

func (m *Manager) setImage(project, id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.images == nil {
		m.images = map[string]string{}
	}
	m.images[project] = id
}

// Tools installs what is asked for and makes it the project's image.
func (m *Manager) Tools(ctx context.Context, r ToolsRequest) (ToolsResult, error) {
	if err := validRun(r.Project); err != nil {
		return ToolsResult{}, err
	}
	for _, p := range append(append([]string{}, r.Packages...), r.All...) {
		if !packageName.MatchString(p) {
			return ToolsResult{}, fmt.Errorf("%w: bad package name %q", ErrInvalid, p)
		}
	}
	m.toolsMu.Lock() // one at a time: each is a container with a network
	defer m.toolsMu.Unlock()
	tag := m.toolsTag(r.Project)
	old, err := m.d.image(ctx, tag)
	if err != nil && !isNotFound(err) {
		return ToolsResult{}, err
	}
	if len(r.All) == 0 {
		return ToolsResult{Stdout: "@done\n"}, m.dropTools(ctx, r.Project)
	}
	base, err := m.d.image(ctx, m.cfg.Image)
	if err != nil {
		return ToolsResult{}, fmt.Errorf("the sandbox image: %w", err)
	}
	// On top of what is there; from the start when something goes, when the
	// sandbox image has been built anew, or after many installs.
	from, want, depth := m.cfg.Image, r.All, 1
	if n, _ := strconv.Atoi(old.Config.Labels[labelDepth]); len(r.Packages) > 0 && old.ID != "" && old.Config.Labels[labelBase] == base.ID && n < maxDepth {
		from, want, depth = old.ID, r.Packages, n+1
	}
	id, err := m.installer(ctx, r.Project, from)
	if err != nil {
		return ToolsResult{}, err
	}
	defer func() { _ = m.d.remove(context.Background(), id) }()
	ictx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()
	script := fmt.Sprintf("APT=; PKGS='%s'; MAX=%d\n%s\n%s", strings.Join(want, " "), r.MaxBytes, ArchiveScript, installScript)
	res, err := m.d.exec(ictx, id, []string{"sh", "-c", script}, "0:0", "/", 256<<10)
	if errors.Is(ictx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		return ToolsResult{TimedOut: true, ExitCode: 137}, nil
	}
	if err != nil {
		return ToolsResult{}, fmt.Errorf("install: %w", err)
	}
	out := ToolsResult{ExitCode: res.ExitCode, Stdout: clean(res.Stdout), Stderr: clean(res.Stderr)}
	if out.ExitCode != 0 {
		return out, nil
	}
	if strings.Contains(out.Stdout, "@done") {
		made, err := m.d.commit(ctx, id, tag, map[string]string{labelTools: m.volume, labelBase: base.ID, labelDepth: strconv.Itoa(depth)})
		if err != nil {
			return ToolsResult{}, fmt.Errorf("keep the project's image: %w", err)
		}
		m.setImage(r.Project, made)
		if old.ID != "" && old.ID != made {
			_ = m.d.removeImage(ctx, old.ID) // stays while containers use it; pruned at the next start
		}
		m.cfg.Log.Info("tools installed for a project", "project", r.Project, "packages", want, "depth", depth)
	}
	m.renew(ctx, r)
	return out, nil
}

// installer starts the container packages are installed in: root with the few
// rights apt needs, and the default network. Never gVisor: Docker cannot keep
// what was changed inside it.
func (m *Manager) installer(ctx context.Context, project, image string) (string, error) {
	who := Who{Run: project, Agent: "tools", Access: AccessSolo}
	if err := m.prepare(who); err != nil {
		return "", err
	}
	name := "ma-sbx-tools-" + shortHash(m.volume) + "-" + project[len(project)-12:]
	_ = m.d.remove(ctx, name) // left over from a crash
	id, err := m.d.create(ctx, name, map[string]any{
		"Image": image, "User": "0:0", "WorkingDir": "/", "Cmd": []string{"sleep", strconv.Itoa(int(installTimeout.Seconds()) + 60)},
		"Labels": map[string]string{labelVolume: m.volume, labelRun: project, labelAgent: "tools"},
		"HostConfig": map[string]any{
			"Runtime": "runc", "CapDrop": []string{"ALL"},
			"CapAdd":      []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "SETUID", "SETGID"},
			"SecurityOpt": []string{"no-new-privileges"}, "PidsLimit": 512, "Memory": int64(2) << 30,
			"Mounts": []map[string]any{{"Type": "volume", "Source": m.volume, "Target": "/cache",
				"VolumeOptions": map[string]any{"Subpath": "runs/" + project + "/agents/tools"}}},
		},
	})
	if err != nil {
		return "", fmt.Errorf("create the installer: %w", err)
	}
	if err := m.d.start(ctx, id); err != nil {
		_ = m.d.remove(context.Background(), id)
		return "", fmt.Errorf("start the installer: %w", err)
	}
	return id, nil
}

// renew gives up the container of the agent that asked when it is not of the
// project's current image: its next command starts a new one. The others keep
// theirs, with what runs in them, until those end.
func (m *Manager) renew(ctx context.Context, r ToolsRequest) {
	now := m.imageFor(ctx, r.Project)
	m.mu.Lock()
	b := m.boxes[r.Run+"/"+r.Agent]
	if b == nil || b.image == now {
		m.mu.Unlock()
		return
	}
	delete(m.boxes, r.Run+"/"+r.Agent)
	m.mu.Unlock()
	_ = m.d.remove(ctx, b.id)
	m.signal()
}

// dropTools removes a project's image; its containers start from the
// sandbox image again.
func (m *Manager) dropTools(ctx context.Context, project string) error {
	m.setImage(project, "")
	return m.d.removeImage(ctx, m.toolsTag(project))
}

// pruneTools removes images of earlier installs that no container uses.
func (m *Manager) pruneTools(ctx context.Context) {
	f := fmt.Sprintf(`{"dangling":["true"],"label":["%s=%s"]}`, labelTools, m.volume)
	if err := m.d.do(ctx, http.MethodPost, "/images/prune?filters="+url.QueryEscape(f), nil, nil); err != nil {
		m.cfg.Log.Warn("prune the projects' old images", "err", err)
	}
}
