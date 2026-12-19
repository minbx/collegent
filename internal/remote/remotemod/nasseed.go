package remotemod

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"path"
	"strings"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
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
func (m *Module) seedNAS(ctx context.Context, s module.Seat, w remote.Where) {
	st := state(s.Run)
	if st == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.seeded == nil {
		st.seeded = map[string]bool{}
	}
	if st.seededFiles == nil {
		st.seededFiles = map[string]map[string]bool{}
	}
	if st.offered == nil {
		st.offered = map[string]map[string]bool{}
	}
	first := !st.seeded[w.Computer]
	st.seeded[w.Computer] = true
	nas := s.Run.NAS()
	if nas == nil {
		return
	}
	es, err := nas.Tree(ctx)
	if err != nil {
		m.log.Warn("seed remote NAS: list", "run", s.Run.ID(), "err", err)
		return
	}
	offered := st.offered[w.Computer]
	if offered == nil {
		offered = map[string]bool{}
		st.offered[w.Computer] = offered
	}
	var origins map[string]core.FileOrigin
	if !first {
		origins = s.Files.Origins(ctx)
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
		data, err := nas.Raw(ctx, e.Path, maxSeedFile+1)
		if err != nil {
			m.log.Warn("seed remote NAS: read", "run", s.Run.ID(), "path", e.Path, "err", err)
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
		done, err = m.svc.SeedNAS(ctx, w, buf.Bytes())
		if err == nil && !done {
			// Used before (a resumed run): add what it lacks instead.
			done, err = m.svc.AddNAS(ctx, w, buf.Bytes())
		}
	} else {
		done, err = m.svc.AddNAS(ctx, w, buf.Bytes())
	}
	switch {
	case err != nil:
		m.log.Warn("seed remote NAS", "run", s.Run.ID(), "computer", w.Computer, "err", err)
	case done:
		// What the computer got from the platform: if it is deleted or
		// moved there later, the platform drops it too.
		got := st.seededFiles[w.Computer]
		if got == nil {
			got = map[string]bool{}
			st.seededFiles[w.Computer] = got
		}
		for _, k := range sent {
			got[k] = true
			offered[k] = true
		}
		m.log.Info("brought the team NAS to a remote computer", "run", s.Run.ID(), "computer", w.Computer, "files", n, "skipped", skipped, "first", first)
	}
}
