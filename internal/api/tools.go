package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/toolcfg"
)

func (s *Server) toolsOverview(ctx context.Context) ToolsOverview {
	st := s.Sandbox.Status(ctx)
	return ToolsOverview{Settings: s.Tools.Settings(), Backends: s.Tools.Backends(), Catalog: s.Runner.Catalog(), Sandbox: SandboxStatus{
		Available: st.Available, Runtime: st.Runtime, GVisor: st.GVisor,
		Image: st.Image, ImageOK: st.ImageOK, Active: st.Active, Error: st.Error,
	}}
}

func (s *Server) toolErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, toolcfg.ErrInvalid):
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), toolcfg.ErrInvalid.Error()+": "))
	case errors.Is(err, toolcfg.ErrNotFound):
		writeErr(w, http.StatusNotFound, "Search backend not found")
	default:
		s.internal(w, err)
	}
}

func (s *Server) getTools(w http.ResponseWriter, r *http.Request, _ auth.User) {
	writeJSON(w, http.StatusOK, s.toolsOverview(r.Context()))
}

func (s *Server) putToolSettings(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in core.ToolSettings
	if !decodeBody(w, r, &in) {
		return
	}
	// Changing how sandboxes run takes effect now, not at the next restart.
	// Switch first: if the machine cannot do what was asked (say runsc
	// without gVisor), the setting is not saved and the page shows why.
	mode := strings.TrimSpace(in.SandboxMode)
	in.NativeComputer, in.NativeDataDir = strings.TrimSpace(in.NativeComputer), strings.TrimRight(strings.TrimSpace(in.NativeDataDir), "/")
	if mode == toolcfg.SandboxModeNative {
		// The sandbox service keeps its containers mode for the file tools;
		// only commands go to the host.
		if err := s.checkNative(r.Context(), in); err != nil {
			s.toolErr(w, fmt.Errorf("%w: %v", toolcfg.ErrInvalid, err))
			return
		}
	} else if cur := s.Tools.Settings().SandboxMode; mode != cur {
		if !toolcfg.ValidSandboxMode(mode) {
			s.toolErr(w, fmt.Errorf("%w: 沙箱运行方式只能是 auto、runsc、runc 或 native", toolcfg.ErrInvalid))
			return
		}
		if _, err := s.Sandbox.SetMode(r.Context(), mode); err != nil {
			s.toolErr(w, fmt.Errorf("%w: 沙箱运行方式没换成：%v", toolcfg.ErrInvalid, err))
			return
		}
	}
	if _, err := s.Tools.SaveSettings(r.Context(), in); err != nil {
		s.toolErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.toolsOverview(r.Context()))
}

// foldUnknownTools puts calls of tools that do not exist (a model made the
// name up) into one row, so they are not listed as tools.
func foldUnknownTools(stats []core.ToolStat, catalog []core.ToolInfo) []core.ToolStat {
	known := map[string]bool{}
	for _, t := range catalog {
		known[t.Name] = true
	}
	out := make([]core.ToolStat, 0, len(stats))
	bad := core.ToolStat{Name: "（不存在的工具）", Invalid: true}
	for _, st := range stats {
		if known[st.Name] {
			out = append(out, st)
			continue
		}
		bad.AvgMS = (bad.AvgMS*float64(bad.Calls) + st.AvgMS*float64(st.Calls)) / float64(max(bad.Calls+st.Calls, 1))
		bad.Calls += st.Calls
		bad.Errors += st.Errors
		if len(bad.Examples) < 5 {
			bad.Examples = append(bad.Examples, st.Name)
		}
	}
	if bad.Calls > 0 {
		out = append(out, bad)
	}
	return out
}

func (s *Server) toolStats(w http.ResponseWriter, r *http.Request, _ auth.User) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 365 {
		days = 7
	}
	stats, err := s.Store.ToolStats(r.Context(), time.Now().AddDate(0, 0, -days))
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ToolStatsResponse{Days: days, Stats: foldUnknownTools(stats, s.Runner.Catalog())})
}

func (s *Server) saveSearchBackend(w http.ResponseWriter, r *http.Request, create bool) {
	var req SaveSearchBackendRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if !create {
		req.Backend.ID = r.PathValue("id")
	}
	action := toolcfg.KeyAction(req.KeyAction)
	switch action {
	case "":
		action = toolcfg.KeyKeep
	case toolcfg.KeyKeep, toolcfg.KeySet, toolcfg.KeyClear:
	default:
		writeErr(w, http.StatusBadRequest, "Invalid key_action")
		return
	}
	b, err := s.Tools.SaveBackend(r.Context(), toolcfg.BackendInput{Backend: req.Backend, KeyAction: action, APIKey: req.APIKey}, create)
	if err != nil {
		s.toolErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) createSearchBackend(w http.ResponseWriter, r *http.Request, _ auth.User) {
	s.saveSearchBackend(w, r, true)
}

func (s *Server) updateSearchBackend(w http.ResponseWriter, r *http.Request, _ auth.User) {
	s.saveSearchBackend(w, r, false)
}

func (s *Server) deleteSearchBackend(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if err := s.Tools.DeleteBackend(r.Context(), r.PathValue("id")); err != nil {
		s.toolErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) testSearchBackend(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req TestSearchRequest
	if !decodeBody(w, r, &req) {
		return
	}
	q := strings.TrimSpace(req.Query)
	if q == "" {
		q = "multi-agent systems"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	results, took, err := s.Tools.TestBackend(ctx, r.PathValue("id"), q)
	if errors.Is(err, toolcfg.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "Search backend not found")
		return
	}
	res := TestSearchResult{LatencyMS: took.Milliseconds(), Results: []SearchHit{}}
	if err != nil {
		res.Error = err.Error()
		writeJSON(w, http.StatusOK, res)
		return
	}
	res.OK = true
	for _, h := range results {
		res.Results = append(res.Results, SearchHit{Title: h.Title, URL: h.URL, Snippet: h.Snippet, Published: h.Published})
	}
	writeJSON(w, http.StatusOK, res)
}

// checkNative: native mode needs the host as a remote computer and the
// host's path of the sandbox data directory.
func (s *Server) checkNative(ctx context.Context, in core.ToolSettings) error {
	if in.NativeComputer == "" {
		return errors.New("本机模式要选一台远程电脑作为本机（宿主机上给智能体用的专用账号）")
	}
	if s.Native == nil {
		return errors.New("平台没有启用远程电脑")
	}
	found := false
	for _, c := range s.Native.Computers() {
		if c.ID == in.NativeComputer {
			found = c.Enabled
		}
	}
	if !found {
		return fmt.Errorf("没有启用的远程电脑 %q", in.NativeComputer)
	}
	if !path.IsAbs(in.NativeDataDir) || path.Clean(in.NativeDataDir) != in.NativeDataDir {
		return errors.New("本机模式要填沙箱数据目录在宿主机上的绝对路径（沙箱服务 /data 在宿主机上看到的位置）")
	}
	// Look there: a wrong directory (one level up, say) makes every agent's
	// first command fail, and the file tools and the commands would see
	// different files. The sandbox data has the mode file and runs/.
	runs := in.NativeDataDir + "/runs"
	q := "'" + strings.ReplaceAll(in.NativeDataDir, "'", `'\''`) + "'"
	res, err := s.Native.ExecIn(ctx, in.NativeComputer, remote.Native{Workspace: runs, NAS: runs, TimeoutSec: 30,
		Command: "test -f " + q + "/sandbox_mode && test -d " + q + "/runs && echo sandbox-data"})
	if err != nil {
		return fmt.Errorf("连不上本机账号 %s：%v", in.NativeComputer, err)
	}
	if !strings.Contains(res.Stdout, "sandbox-data") {
		return fmt.Errorf("%s 在宿主机上不是沙箱数据目录（里面应该有 sandbox_mode 文件和 runs 目录，就是沙箱服务的 /data；数据卷一般要 bind mount 出来，账号才进得去）", in.NativeDataDir)
	}
	return nil
}
