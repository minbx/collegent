package orchestrator

// read-before-write: a file tool may not replace a file the agent has not
// read in this run, and may not replace one that changed since it read it
// (an optimistic lock on a sha256 of the bytes on disk).
//
// Why the tool layer: asking agents to read first did not work — a run
// overwrote a file it had read minutes earlier (the content had changed under
// it), and other runs wrote files they never looked at. The check therefore
// lives here, in the tools that write: sandbox_write_file, remote_write_file,
// sandbox_download, remote_download and sandbox_import. Writes made by
// commands (sandbox_run, remote_run with redirections or heredocs) cannot be
// intercepted here.
//
// The state is per run (runState.reads), never shared between runs. The key
// is the absolute path as the tool resolved it, namespaced by the kind of
// computer and the agent: each agent has its own workspace (sandbox and
// remote), so one member reading a private file must not let another one
// replace it; team NAS paths are per agent on purpose too — whoever
// overwrites a shared file has to look at it themselves.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/tools"
)

const (
	// maxHashBytes: how much of a file the gate reads to hash it (sandbox).
	maxHashBytes = 64 << 20
	// maxRemoteHashBytes: the same over SSH, where large transfers are slow.
	maxRemoteHashBytes = 8 << 20
)

// fileReadState is what the gate remembers about one file an agent read: the
// absolute path, the sha256 of the content at that moment, and when.
type fileReadState struct {
	Path   string    `json:"path"`
	Hash   string    `json:"hash"` // sha256 hex; "" when the file is too large to hash
	Size   int64     `json:"size"`
	ReadAt time.Time `json:"read_at"`
	Agent  string    `json:"agent"`
}

// readStates is a run's "files I have read" set, one per run.
type readStates struct {
	mu      sync.Mutex
	files   map[string]fileReadState
	refused int // how many writes the gate refused (both reasons)
	unread  int
	stale   int
}

func (s *readStates) get(key string) (fileReadState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.files[key]
	return st, ok
}

func (s *readStates) put(key string, st fileReadState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.files == nil {
		s.files = map[string]fileReadState{}
	}
	s.files[key] = st
}

func (s *readStates) drop(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.files, key)
}

// refuse counts one refused write and returns the totals, for the log line.
func (s *readStates) refuse(stale bool) (total, unread, staleN int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refused++
	if stale {
		s.stale++
	} else {
		s.unread++
	}
	return s.refused, s.unread, s.stale
}

// RefusedCount is how many writes the read-before-write gate refused so far.
func (s *readStates) RefusedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused
}

// fileSnapshot is what a probe saw on disk right now.
type fileSnapshot struct {
	Path   string // absolute path the tool resolved
	Exists bool
	Hash   string // sha256 hex; "" when the file is too large or binary to hash
	Size   int64
}

// fileProbe looks at one path the way the tool about to write it would.
type fileProbe func(ctx context.Context, path string) (fileSnapshot, error)

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// fileMissing reports whether a read failed because the file is not there.
func fileMissing(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sandbox.ErrNotFound) || errors.Is(err, remote.ErrNoSuchFile) {
		return true
	}
	var se *sandbox.ServiceError
	return errors.As(err, &se) && se.Status == http.StatusNotFound
}

// sameContent compares what the agent read with what is on disk now. A file
// too large to hash falls back to its size: weaker, but still catches the
// usual "someone else replaced it" case.
func sameContent(read fileReadState, now fileSnapshot) bool {
	if read.Hash != "" && now.Hash != "" {
		return read.Hash == now.Hash
	}
	return read.Size == now.Size
}

// readBeforeWrite is the gate every file-writing tool goes through before it
// touches anything. It returns an error whose text the agent sees (and can
// act on: read the file, then write again); nil means the write may go ahead.
func (r *Runner) readBeforeWrite(ctx context.Context, rs *runState, agentID, ns, p string, probe fileProbe) error {
	snap, err := probe(ctx, p)
	if err != nil {
		// The gate cannot see the current content: a write could silently
		// overwrite someone's change, so it is refused rather than waved on.
		r.refuseWrite(ctx, rs, agentID, ns+":"+p, "unchecked", err)
		return fmt.Errorf("无法确认 %s 的当前内容（%v），为避免覆盖别人刚改过的文件，这次写入被拒绝：请先用读取工具确认该文件", p, err)
	}
	if !snap.Exists {
		return nil // a new file: nothing to read, nothing to overwrite
	}
	key := ns + ":" + snap.Path
	read, ok := rs.reads.get(key)
	if !ok {
		r.refuseWrite(ctx, rs, agentID, key, "unread", nil)
		return fmt.Errorf("必须先读取该文件才能修改：%s（请先用读取工具看一眼当前内容）", snap.Path)
	}
	if !sameContent(read, snap) {
		r.refuseWrite(ctx, rs, agentID, key, "changed", nil)
		return fmt.Errorf("该文件在你读取之后已被修改：%s（请重新读取后再改）", snap.Path)
	}
	return nil
}

// refuseWrite records one refused write: a log line for statistics, an
// annotation on the tool result, and the counters.
func (r *Runner) refuseWrite(ctx context.Context, rs *runState, agentID, key, reason string, cause error) {
	total, unread, stale := rs.reads.refuse(reason == "changed")
	tools.Annotate(ctx, "read_before_write", "refused:"+reason)
	args := []any{"run", rs.id, "agent", agentID, "path", key, "reason", reason, "refused_total", total, "unread_total", unread, "stale_total", stale}
	if cause != nil {
		args = append(args, "err", cause)
	}
	if r.log != nil {
		r.log.Warn("file write refused: read-before-write", args...)
	}
}

// recordRead remembers a file an agent just read (its path, hash and size).
// A read that failed to be hashed is not fatal: the read itself succeeded,
// only a later write will have to look again.
func (r *Runner) recordRead(ctx context.Context, rs *runState, agentID, ns, p string, probe fileProbe) {
	snap, err := probe(ctx, p)
	if err != nil {
		if r.log != nil {
			r.log.Warn("read-before-write: could not hash a file that was read", "run", rs.id, "agent", agentID, "path", p, "err", err)
		}
		return
	}
	if !snap.Exists {
		rs.reads.drop(ns + ":" + p)
		return
	}
	rs.reads.put(ns+":"+snap.Path, fileReadState{
		Path: snap.Path, Hash: snap.Hash, Size: snap.Size, ReadAt: time.Now(), Agent: agentID,
	})
}

// recordWritten remembers the file a tool just wrote, so the next write by
// the same agent does not need another read.
func (r *Runner) recordWritten(ctx context.Context, rs *runState, agentID, ns, p string, probe fileProbe) {
	r.recordRead(ctx, rs, agentID, ns, p, probe)
}

// sandboxProbe hashes a file in an agent's sandbox.
func (r *Runner) sandboxProbe(who sandbox.Who) fileProbe {
	return func(ctx context.Context, p string) (fileSnapshot, error) {
		res, err := r.sandbox.Read(ctx, sandbox.ReadRequest{Who: who, Path: p, MaxBytes: maxHashBytes, Raw: true})
		if err == nil {
			return fileSnapshot{Path: res.Path, Exists: true, Hash: hashBytes(res.Data), Size: res.Size}, nil
		}
		if fileMissing(err) {
			return fileSnapshot{}, nil
		}
		// Too large to read whole: keep the size, give up on the hash.
		small, err2 := r.sandbox.Read(ctx, sandbox.ReadRequest{Who: who, Path: p, MaxBytes: 1024})
		if err2 != nil {
			if fileMissing(err2) {
				return fileSnapshot{}, nil
			}
			return fileSnapshot{}, err
		}
		return fileSnapshot{Path: small.Path, Exists: true, Size: small.Size}, nil
	}
}

// remoteProbe hashes a file on a remote computer (for text files the bytes
// read back are the file's bytes).
func (r *Runner) remoteProbe(w remote.Where) fileProbe {
	return func(ctx context.Context, p string) (fileSnapshot, error) {
		f, err := r.remote.Read(ctx, w, p, maxRemoteHashBytes)
		if err != nil {
			if fileMissing(err) {
				return fileSnapshot{}, nil
			}
			return fileSnapshot{}, err
		}
		if f.Path == "" {
			return fileSnapshot{}, nil // nothing read back: treat it as not there
		}
		snap := fileSnapshot{Path: f.Path, Exists: true, Size: f.Size}
		if !f.Truncated && !f.Binary {
			snap.Hash = hashBytes([]byte(f.Text))
		}
		return snap, nil
	}
}
