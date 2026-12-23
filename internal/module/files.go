package module

import (
	"context"
	"time"

	"github.com/minbx/collegent/internal/core"
)

// FileState is what a probe saw of a file just now.
type FileState struct {
	Path   string // the absolute path the tool resolved
	Exists bool
	Hash   string // sha256 hex; "" when the file is too large or binary to hash
	Size   int64
}

// Probe looks at a path the way the tool about to write it would.
type Probe func(ctx context.Context, path string) (FileState, error)

// How a file in the team's shared directory was made (Files.SetOrigin).
const (
	MadeByHand    = "written" // a file tool wrote the text the agent gave
	MadeByCommand = "command" // a command's output
	MadeMixed     = "mixed"   // a command's output with text the command itself wrote in
	// MadeByImport: copied from another team of the project; the origin's
	// Computer says from which task.
	MadeByImport = "imported"
)

// Files is the platform's account of the files an agent works on, for tools
// that read and write files on a computer.
type Files interface {
	// Read records a file the agent just read: reading a file is what
	// allows the agent to change it later. ns names the computer and the
	// agent, e.g. "remote:gpu:member-1".
	Read(ctx context.Context, ns, path string, probe Probe)
	// BeforeWrite is nil when the agent may write path: a new file, or one
	// it read that nobody changed since. The error is for the agent.
	BeforeWrite(ctx context.Context, ns, path string, probe Probe) error
	// Written records the agent's own write, so it may write again.
	Written(ctx context.Context, ns, path string, probe Probe)

	// NASKey is the run file tree's name (nas/…) for a path in the team's
	// shared directory; relative: a relative nas/… path is there too.
	NASKey(path string, relative bool) (string, bool)
	// GuardHandWrite refuses writing by hand over a file a command made.
	GuardHandWrite(ctx context.Context, key string) error
	// SetOrigin records how a file of the shared directory was made, and on
	// which computer.
	SetOrigin(key, how, computer string)
	// Origins are the recorded origins of the run's shared files, by key.
	Origins(ctx context.Context) map[string]core.FileOrigin
	// HowMade says how a command made the files it wrote.
	HowMade(command string) string
	// CommandRan records how the files a command on the agent's own computer
	// created or changed in the shared directory since it started were made.
	CommandRan(ctx context.Context, since time.Time, how string)
	// OtherRuns is the warning for the agent when a command or path reaches
	// into another run's directory; "" when it does not.
	OtherRuns(text string) string
}

// NAS is the team's shared directory on the platform, which the leader,
// the Commander and the user see.
type NAS interface {
	Tree(ctx context.Context) ([]NASFile, error)
	// Raw reads a file of the run's tree (path as Tree gives it), at most max bytes.
	Raw(ctx context.Context, path string, max int64) ([]byte, error)
	// Read reads a file under /nas as agent: the path it resolved and the bytes.
	Read(ctx context.Context, agent, path string, max int) (string, []byte, error)
	// Write writes a file under /nas as agent; the path it was saved at.
	Write(ctx context.Context, agent, path string, data []byte) (string, error)
	Delete(ctx context.Context, agent, path string) error
}

// NASFile is an entry of the run's file tree.
type NASFile struct {
	Path     string
	Dir      bool
	Size     int64
	Modified time.Time
}

// DescribeOrigin says in a few words where a file came from; names gives
// the agents' names by ID.
func DescribeOrigin(o core.FileOrigin, names map[string]string) string {
	who := names[o.Agent]
	if who == "" {
		who = o.Agent
	}
	switch {
	case o.How == MadeByImport:
		return who + "从本项目的其他任务复制来的：" + o.Computer
	case o.How == MadeByHand:
		return who + "用文件工具手写的"
	case o.How == MadeMixed && o.Computer != "":
		return who + "在远程电脑 " + o.Computer + " 上运行命令产生的，夹有命令里手写的内容（echo/heredoc）"
	case o.How == MadeMixed:
		return who + "在自己电脑上运行命令产生的，夹有命令里手写的内容（echo/heredoc）"
	case o.Computer != "":
		return who + "在远程电脑 " + o.Computer + " 上运行命令产生的"
	default:
		return who + "在自己电脑上运行命令产生的"
	}
}
