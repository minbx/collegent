package sandboxmod

import (
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// Tools the agents' computers lack. In containers the project gets an image
// with them (sandbox/tools.go). In native mode agents work as an ordinary
// account of the host: sudo fails (97 times in 22 runs before 12-23), and
// unpacking packages by hand took them long and was lost with the run. With
// install_tools the platform fetches Debian packages (apt checks their
// signatures), unpacks them into the project's own directory and lays that
// over the system directories in the project's agents' view: they are as if
// installed, for every agent of the project from the next command on, and
// the host has none of it. Nobody is asked (12-23); the page says who
// installed what, and an admin can take it away.

//go:embed install.sh
var installScript string

const (
	// maxInstall caps one download, installTimeout one install (seconds).
	maxInstall     = 1500 << 20
	installTimeout = 600
)

var packageName = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{1,99}$`)

// toolsOwner has a project's tools as an agent has its workspace: the
// sandbox service makes the directory, for the account the host shares.
func toolsOwner(project string) sandbox.Who {
	return sandbox.Who{Run: project, Agent: "tools", Access: sandbox.AccessSolo}
}

func toolsDir(set core.ToolSettings, project string) string {
	if project == "" {
		return ""
	}
	ws, _ := nativeDirs(set.NativeDataDir, toolsOwner(project))
	return ws
}

type installInput struct {
	Packages []string `json:"packages" jsonschema:"required" jsonschema_description:"Debian or Ubuntu package names, e.g. [\"xxd\", \"qemu-system-misc\"]. If you only know the command, give its name: when no package is called that, you get names that come close"`
	Why      string   `json:"why" jsonschema:"required" jsonschema_description:"One sentence on what you need them for, for the record"`
}

func (m *Module) installTool(s module.Seat) tools.Tool {
	return tools.NewFunc("install_tools", "Install command-line tools and libraries that this computer lacks, from the official package archive of its system (Debian or Ubuntu), dependencies included. "+
		"Use this instead of sudo or apt, which do not work here, and instead of unpacking packages by hand. It takes seconds; the commands are then there as if installed, "+
		"for every agent of this project and for later tasks, so do not install what is already there. "+
		"Not for services that must keep running, drivers or changes to the system: report those as a blocker. For Python or Node packages use pip (in a venv) or npm.",
		func(ctx context.Context, _ tools.Env, in installInput) (string, error) {
			var names []string
			for _, p := range in.Packages {
				p = strings.ToLower(strings.TrimSpace(p))
				if !packageName.MatchString(p) {
					return "", fmt.Errorf("%q is not a package name", p)
				}
				if !slices.Contains(names, p) {
					names = append(names, p)
				}
			}
			if len(names) == 0 || len(names) > 30 {
				return "", errors.New("give 1 to 30 package names")
			}
			t := core.ProjectTool{ID: newID(), ProjectID: s.Run.ProjectID(), Packages: names, Why: strings.TrimSpace(in.Why), AgentID: s.AgentID}
			if s.Role == prompts.Commander {
				t.ConversationID = s.Run.ID()
			} else {
				t.RunID = s.Run.ID()
			}
			return m.install(ctx, settingsOf(s.Run), t)
		})
}

func (m *Module) install(ctx context.Context, set core.ToolSettings, t core.ProjectTool) (string, error) {
	defer m.lock(t.ProjectID)()
	native := set.SandboxMode == toolcfg.SandboxModeNative
	var res HostResult
	var err error
	if native {
		res, err = m.runInstaller(ctx, set, t.ProjectID, "add", t.ID, strings.Join(t.Packages, " "))
	} else {
		res, err = m.installImage(ctx, t.ProjectID, "", t)
	}
	if err != nil {
		return "", err
	}
	var missing, log []string
	already, system := false, ""
	for _, l := range strings.Split(res.Stdout, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		switch k {
		case "@bytes":
			t.Bytes, _ = strconv.ParseInt(v, 10, 64)
		case "@pkg":
			t.Installed = append(t.Installed, v)
		case "@cmd":
			if !slices.Contains(t.Commands, v) {
				t.Commands = append(t.Commands, v)
			}
		case "@missing":
			name, near, _ := strings.Cut(v, " ")
			if near = strings.Join(strings.Fields(near), "、"); near == "" {
				near = "没找到"
			}
			missing = append(missing, name+"（可能是这些包："+near+"）")
		case "@log":
			log = append(log, v)
		case "@system":
			system = v
		case "@already":
			already = true
		}
	}
	switch {
	case already:
		if !native {
			return "这些已经有了，你的电脑也换上了：" + strings.Join(t.Packages, "、") + "。" + renewed, nil
		}
		return "这些已经装好了，直接用就行：" + strings.Join(t.Packages, "、"), nil
	case len(missing) > 0:
		return "", fmt.Errorf("系统的官方源里没有叫这些名字的包：%s。换成正确的包名再试；源里确实没有的，用 pip、npm 或从官网下载", strings.Join(missing, "；"))
	case res.ExitCode == 6:
		return "", fmt.Errorf("要下载 %s，超过一次 %s 的上限；分开装，或者只装真正需要的包", tools.SizeText(t.Bytes), tools.SizeText(maxInstall))
	case res.ExitCode == exitNoView:
		return "", errors.New("这台主机不允许普通账号给命令单独的目录视图（系统关掉了 user namespace，或缺 /workspace、/nas 目录），平台装不了。报阻碍，请管理员在主机上安装，或改用容器模式")
	case res.ExitCode == exitNoApt:
		return "", fmt.Errorf("这台主机是 %s，没有 apt，平台装不了。能用 pip（在 venv 里）、npm 或官网的免安装版就自己装到 /workspace；不行就报阻碍，请管理员在主机上安装，或改用容器模式", system)
	case res.TimedOut:
		return "", errors.New("下载或安装超过 10 分钟，已放弃；分开装试试")
	case res.ExitCode == 5:
		return "", errors.New("装上以后系统命令会出错，已经撤回，没有改动任何东西；换一个版本或别的工具")
	case res.ExitCode != 0:
		if len(log) == 0 {
			log = []string{tools.ClipLine(res.Stderr, 400)}
		}
		return "", fmt.Errorf("没有装上：%s", strings.Join(log, " "))
	}
	slices.Sort(t.Commands)
	if _, err := m.st.AddProjectTool(context.WithoutCancel(ctx), t); err != nil {
		m.log.Warn("record installed tools", "project", t.ProjectID, "packages", t.Packages, "err", err)
	}
	m.log.Info("tools installed for a project", "project", t.ProjectID, "packages", t.Packages, "agent", t.AgentID, "bytes", t.Bytes)
	note := "本项目的智能体现在都能用，下一条命令起生效"
	if !native {
		note = "下一条命令起生效。" + renewed + "同项目的其他智能体，电脑下次启动时也会有；急用就让他也调用一次 install_tools"
	}
	out := map[string]any{"installed": t.Installed, "note": note}
	if n := len(t.Commands); n > 60 {
		out["commands"], out["more_commands"] = t.Commands[:60], n-60
	} else {
		out["commands"] = t.Commands
	}
	return tools.ToJSON(out), nil
}

// renewed: in a container the tools come with a new one.
const renewed = "你的电脑重新启动过：/workspace 和 /nas 的文件都在，/tmp 清空了，后台程序要重新运行。"

// installImage has the sandbox service make the project's image with t's
// packages added, or without the ones of the record without.
func (m *Module) installImage(ctx context.Context, project, without string, t core.ProjectTool) (HostResult, error) {
	have, err := m.st.ListProjectTools(ctx, project)
	if err != nil {
		return HostResult{}, err
	}
	all := slices.Clone(t.Packages)
	for _, x := range have {
		if x.ID == without {
			continue
		}
		for _, p := range x.Packages {
			if !slices.Contains(all, p) {
				all = append(all, p)
			}
		}
	}
	run := t.RunID
	if run == "" {
		run = t.ConversationID
	}
	res, err := m.sv.Tools(ctx, sandbox.ToolsRequest{Project: project, Run: run, Agent: t.AgentID, Packages: t.Packages, All: all, MaxBytes: maxInstall})
	return HostResult{ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr, TimedOut: res.TimedOut}, err
}

const (
	// exitNoView is what the installer ends with where the host cannot give
	// a command a view of its own: the tools could not be shown to anyone.
	exitNoView = 97
	// exitNoApt: the host is no Debian or Ubuntu; @system names it.
	exitNoApt = 98
)

func (m *Module) runInstaller(ctx context.Context, set core.ToolSettings, project, act, id, arg string) (HostResult, error) {
	if m.host == nil {
		return HostResult{}, errors.New("native mode: remote computers are not available")
	}
	who := toolsOwner(project)
	if _, err := m.sv.List(ctx, sandbox.ListRequest{Who: who, Path: "/workspace"}); err != nil {
		return HostResult{}, fmt.Errorf("prepare the tools directory: %w", err)
	}
	dir := toolsDir(set, project)
	// Every value is an ID of ours or a checked package name.
	head := fmt.Sprintf("ACT=%s ID=%s PKGS='%s' MAX=%d\n", act, id, arg, maxInstall)
	return m.host.ExecIn(ctx, set.NativeComputer, project, HostCommand{Workspace: dir, NAS: path.Join(dir, "nas"),
		Command: head + sandbox.ArchiveScript + installScript, Fallback: fmt.Sprintf("exit %d", exitNoView), TimeoutSec: installTimeout})
}

// lock lets one change of a project's tools happen at a time.
func (m *Module) lock(project string) (unlock func()) {
	m.mu.Lock()
	if m.installing == nil {
		m.installing = map[string]*sync.Mutex{}
	}
	l := m.installing[project]
	if l == nil {
		l = &sync.Mutex{}
		m.installing[project] = l
	}
	m.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

var (
	notFound = regexp.MustCompile(`(?m)(?:^|: |line )\d*:? ?([A-Za-z0-9][A-Za-z0-9_.+-]*): (?:command )?not found$`)
	noSudo   = regexp.MustCompile(`(?m)^sudo: .*(owned by uid 0|password is required|no tty|not allowed)`)
)

// missingHint tells an agent whose command lacked a tool how to get it.
func (m *Module) missingHint(ctx context.Context, project string, native bool, output string) string {
	var names []string
	for _, x := range notFound.FindAllStringSubmatch(output, -1) {
		if x[1] != "sudo" && x[1] != "sh" && !slices.Contains(names, x[1]) && len(names) < 5 {
			names = append(names, x[1])
		}
	}
	switch {
	case len(names) > 0:
		if !native { // installed by a teammate since this computer started?
			ts, _ := m.st.ListProjectTools(ctx, project)
			for _, t := range ts {
				for _, n := range names {
					if slices.Contains(t.Commands, n) {
						return "项目里已经装过 " + n + "，只是你的电脑启动得更早。用 install_tools 再填一次 " + strings.Join(t.Packages, "、") + "，你的电脑就会换上。"
					}
				}
			}
		}
		return "这台电脑上没有 " + strings.Join(names, "、") + "。需要的话用 install_tools 装（填包名；只知道命令名就填命令名）。"
	case noSudo.MatchString(output) || strings.Contains(output, "sudo: not found"):
		return "这里不能用 sudo。装软件用 install_tools；要改系统设置就报阻碍。"
	}
	return ""
}

// ---- the page ----

func (m *Module) Routes(mux *http.ServeMux, h module.HTTP) {
	m.http = h
	mux.HandleFunc("GET /api/projects/{id}/tools", h.Viewer(m.listTools))
	mux.HandleFunc("DELETE /api/projects/{id}/tools/{tool}", h.Admin(m.removeTools))
}

func (m *Module) listTools(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ts, err := m.st.ListProjectTools(r.Context(), r.PathValue("id"))
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, ts)
}

// removeTools takes one install away: what the others brought is laid out
// again without it.
func (m *Module) removeTools(w http.ResponseWriter, r *http.Request, _ auth.User) {
	project, id := r.PathValue("id"), r.PathValue("tool")
	defer m.lock(project)()
	ts, err := m.st.ListProjectTools(r.Context(), project)
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	if !slices.ContainsFunc(ts, func(t core.ProjectTool) bool { return t.ID == id }) {
		module.WriteErr(w, http.StatusNotFound, "These tools are not installed (any more)")
		return
	}
	var res HostResult
	if set := m.settings(); set.SandboxMode == toolcfg.SandboxModeNative {
		res, err = m.runInstaller(r.Context(), set, project, "remove", newID(), id)
	} else {
		res, err = m.installImage(r.Context(), project, id, core.ProjectTool{})
	}
	if err != nil || res.ExitCode != 0 {
		m.log.Warn("remove a project's tools", "project", project, "id", id, "exit", res.ExitCode, "stderr", res.Stderr, "err", err)
		module.WriteErr(w, http.StatusBadGateway, "The tools could not be removed; the server log says why")
		return
	}
	if err := m.st.DeleteProjectTool(r.Context(), project, id); err != nil && !errors.Is(err, store.ErrNotFound) {
		m.http.Internal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
