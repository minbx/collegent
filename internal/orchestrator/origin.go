package orchestrator

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/runrec"
)

// Where the files of a team's shared directory came from. A test log, a
// build output or a command's result is evidence; a teammate writing a file
// of the same name by hand would replace that evidence with an imitation.
// So the platform records, per file, whether it was last written by hand
// (a file tool) or produced by a command, refuses hand-written files over
// command output, and shows the origin wherever files are listed.

// originStore keeps the origins (the database store does).
type originStore interface {
	SetNASFileOrigin(ctx context.Context, runID string, o core.FileOrigin) error
	ListNASFileOrigins(ctx context.Context, runID string) (map[string]core.FileOrigin, error)
}

const (
	madeByHand    = module.MadeByHand
	madeByCommand = module.MadeByCommand
	// madeMixed: a command's output with text the command itself wrote in
	// (echo, heredoc), e.g. a log with a header around real test output.
	madeMixed = module.MadeMixed
)

// howMade says how a command made the files it wrote: by running programs,
// by writing text it contains (echo, printf, a heredoc), or both.
func howMade(command string) string {
	switch {
	case !writesByHand(command):
		return madeByCommand
	case runrec.RunsPrograms(command):
		return madeMixed
	default:
		return madeByHand // the content is in the command, not produced by it
	}
}

// handWrite: a command whose output file content is typed into the command
// itself (here-documents, echo or printf into a file).
var (
	handWrite = regexp.MustCompile(`<<-?\s*['"]?\w+['"]?|(^|[;&|(\s])(echo|printf)\b[^;&|]*[^>&0-9]>>?\s*[^&\s]`)
	// redirections that write no file: into /dev/null, or one stream into another (2>&1)
	noFile = regexp.MustCompile(`[0-9]*>>?\s*/dev/null|[0-9]*>&[0-9]`)
)

func writesByHand(command string) bool {
	return handWrite.MatchString(noFile.ReplaceAllString(command, ""))
}

// nasKey turns a path an agent gave into the run file tree's name for it
// (nas/…). relative: a relative nas/… path also means the shared directory
// (on remote computers it does; on an agent's own computer it is in
// /workspace).
func nasKey(p string, relative bool) (string, bool) {
	p = strings.TrimSpace(p)
	if !strings.HasPrefix(p, "/") {
		if !relative {
			return "", false
		}
		p = "/" + p
	}
	c := path.Clean(p)
	if !strings.HasPrefix(c, "/nas/") {
		return "", false
	}
	return strings.TrimPrefix(c, "/"), true
}

func (r *Runner) setOrigin(rs *runState, key, agent, how, computer string) {
	st, ok := r.store.(originStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := st.SetNASFileOrigin(ctx, rs.id, core.FileOrigin{Path: key, Agent: agent, How: how, Computer: computer}); err != nil {
		r.log.Warn("record file origin", "run", rs.id, "path", key, "err", err)
	}
}

func (r *Runner) origins(ctx context.Context, runID string) map[string]core.FileOrigin {
	st, ok := r.store.(originStore)
	if !ok {
		return nil
	}
	os, err := st.ListNASFileOrigins(ctx, runID)
	if err != nil {
		r.log.Warn("list file origins", "run", runID, "err", err)
		return nil
	}
	return os
}

// guardCommandOutput refuses writing a file by hand where a command's output is.
func (r *Runner) guardCommandOutput(ctx context.Context, rs *runState, key string) error {
	o, ok := r.origins(ctx, rs.id)[key]
	if !ok || (o.How != madeByCommand && o.How != madeMixed) {
		return nil
	}
	return fmt.Errorf("/%s 是%s，不能用文件工具手写覆盖。要更新它，就重新运行产生它的命令；要写说明或分析，请换一个文件名", key, describeOrigin(o, nil))
}

// describeOrigin says in a few words where a file came from.
func describeOrigin(o core.FileOrigin, names map[string]string) string {
	who := names[o.Agent]
	if who == "" {
		who = o.Agent
	}
	switch {
	case o.How == madeByHand:
		return who + "用文件工具手写的"
	case o.How == madeMixed && o.Computer != "":
		return who + "在远程电脑 " + o.Computer + " 上运行命令产生的，夹有命令里手写的内容（echo/heredoc）"
	case o.How == madeMixed:
		return who + "在自己电脑上运行命令产生的，夹有命令里手写的内容（echo/heredoc）"
	case o.Computer != "":
		return who + "在远程电脑 " + o.Computer + " 上运行命令产生的"
	default:
		return who + "在自己电脑上运行命令产生的"
	}
}
