package orchestrator

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/remote"
)

// Limits of what one seed brings to a computer.
const (
	maxSeedFile  = 32 << 20
	maxSeedTotal = 64 << 20
)

// seedNAS brings what is in the run's team NAS on the platform — files
// carried over from an earlier run (continue_from), attachments — to a
// computer the run uses. The first time, only a team directory not used yet
// is filled. After that every use brings the files the platform got since
// (a member's downloads, a teammate's results), without replacing a file the
// computer already has: run 01a25085…adba's leader waited in loops for
// attachments in $NAS on vps1 that the platform had but never sent.
func (r *Runner) seedNAS(ctx context.Context, rs *runState, w remote.Where) {
	rs.nasSync.Lock()
	defer rs.nasSync.Unlock()
	if rs.seeded == nil {
		rs.seeded = map[string]bool{}
	}
	if rs.seededFiles == nil {
		rs.seededFiles = map[string]map[string]bool{}
	}
	if rs.offered == nil {
		rs.offered = map[string]map[string]bool{}
	}
	first := !rs.seeded[w.Computer]
	rs.seeded[w.Computer] = true
	if r.files == nil {
		return
	}
	es, err := r.files.Tree(ctx, rs.id)
	if err != nil {
		r.log.Warn("seed remote NAS: list", "run", rs.id, "err", err)
		return
	}
	offered := rs.offered[w.Computer]
	if offered == nil {
		offered = map[string]bool{}
		rs.offered[w.Computer] = offered
	}
	var origins map[string]core.FileOrigin
	if !first {
		origins = r.origins(ctx, rs.id)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	n, total, skipped := 0, int64(0), 0
	var sent []string
	for _, e := range es {
		rel, ok := strings.CutPrefix(path.Clean("/"+e.Path), "/nas/")
		if e.Dir || !ok || rel == "" {
			continue
		}
		key := "nas/" + rel
		if offered[key] {
			continue
		}
		if o, known := origins[key]; known && o.Computer == w.Computer {
			offered[key] = true // it came from there
			continue
		}
		if e.Size > maxSeedFile || total+e.Size > maxSeedTotal {
			skipped++
			continue
		}
		data, err := r.rawFile(ctx, rs.id, e.Path)
		if err != nil {
			r.log.Warn("seed remote NAS: read", "run", rs.id, "path", e.Path, "err", err)
			skipped++
			continue
		}
		hdr := &tar.Header{Name: rel, Mode: 0o644, Size: int64(len(data)), ModTime: e.Modified, Typeflag: tar.TypeReg}
		if tw.WriteHeader(hdr) != nil {
			return
		}
		if _, err := tw.Write(data); err != nil {
			return
		}
		n++
		total += int64(len(data))
		sent = append(sent, key)
	}
	if tw.Close() != nil || gz.Close() != nil || n == 0 {
		return
	}
	var done bool
	if first {
		done, err = r.remote.SeedNAS(ctx, w, buf.Bytes())
		if err == nil && !done {
			// Used before (a resumed run): add what it lacks instead.
			done, err = r.remote.AddNAS(ctx, w, buf.Bytes())
		}
	} else {
		done, err = r.remote.AddNAS(ctx, w, buf.Bytes())
	}
	switch {
	case err != nil:
		r.log.Warn("seed remote NAS", "run", rs.id, "computer", w.Computer, "err", err)
	case done:
		// What the computer got from the platform: if it is deleted or
		// moved there later, the platform drops it too.
		got := rs.seededFiles[w.Computer]
		if got == nil {
			got = map[string]bool{}
			rs.seededFiles[w.Computer] = got
		}
		for _, k := range sent {
			got[k] = true
			offered[k] = true
		}
		r.log.Info("brought the team NAS to a remote computer", "run", rs.id, "computer", w.Computer, "files", n, "skipped", skipped, "first", first)
	}
}

func (r *Runner) rawFile(ctx context.Context, run, p string) ([]byte, error) {
	resp, err := r.files.Raw(ctx, run, p)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxSeedFile+1))
}
