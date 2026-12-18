package api

import (
	"archive/zip"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/store"
)

// runFiles lists the files in a run's sandboxes (agents' workspaces and
// the team NAS). Humans can see everything, including private workspaces.
func (s *Server) runFiles(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id := r.PathValue("id")
	if _, err := s.Store.GetRun(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "run not found")
		return
	}
	es, err := s.Sandbox.Tree(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusOK, []FileEntry{}) // service down or no files yet
		return
	}
	out := make([]FileEntry, 0, len(es))
	for _, e := range es {
		out = append(out, FileEntry{Path: e.Path, Dir: e.Dir, Size: e.Size, Modified: e.Modified.Format(time.RFC3339)})
	}
	writeJSON(w, http.StatusOK, out)
}

// runFileRaw streams one file. Files are served as attachments with a
// neutral type so agent-written HTML or SVG never renders on our origin,
// except plain text and images the UI previews.
func (s *Server) runFileRaw(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, p := r.PathValue("id"), r.URL.Query().Get("path")
	if _, err := s.Store.GetRun(r.Context(), id); err != nil {
		writeErr(w, http.StatusNotFound, "run not found")
		return
	}
	resp, err := s.Sandbox.Raw(r.Context(), id, p)
	if err != nil {
		writeErr(w, http.StatusNotFound, "File not found")
		return
	}
	defer resp.Body.Close()
	name := path.Base(p)
	ct := "application/octet-stream"
	disposition := "attachment"
	switch ext := strings.ToLower(path.Ext(name)); ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		ct, disposition = mime.TypeByExtension(ext), "inline"
	}
	if r.URL.Query().Get("as") == "text" {
		ct, disposition = "text/plain; charset=utf-8", "inline"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; sandbox")
	w.Header().Set("Cache-Control", "no-store")
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	_, _ = io.Copy(w, resp.Body)
}

// maxZip caps what one zip download may hold.
const maxZip = 1 << 30

// runFilesZip streams some of a run's files as one zip: each ?path= is a
// file or a folder (as listed by runFiles); without any, the team NAS.
func (s *Server) runFilesZip(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id := r.PathValue("id")
	run, err := s.Store.GetRun(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "run not found")
		return
	}
	es, err := s.Sandbox.Tree(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "The file service is unavailable for now")
		return
	}
	want := r.URL.Query()["path"]
	if len(want) == 0 {
		want = []string{"nas"}
	}
	var picked []string
	var total int64
	for _, e := range es {
		if e.Dir {
			continue
		}
		for _, p := range want {
			p = strings.Trim(path.Clean("/"+p), "/")
			if e.Path == p || strings.HasPrefix(e.Path, p+"/") {
				picked = append(picked, e.Path)
				total += e.Size
				break
			}
		}
	}
	if len(picked) == 0 {
		writeErr(w, http.StatusNotFound, "There are no files to package")
		return
	}
	if total > maxZip {
		writeErr(w, http.StatusRequestEntityTooLarge, "Too many files; download them in parts")
		return
	}
	name := strings.TrimSpace(run.TeamName)
	if name == "" {
		name = "files"
	}
	if run.Label != "" {
		name += "-" + run.Label
	}
	name = strings.NewReplacer("/", "-", "\\", "-", "\"", "", ":", "-").Replace(name) + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "no-store")
	zw := zip.NewWriter(w)
	defer zw.Close()
	for _, p := range picked {
		resp, err := s.Sandbox.Raw(r.Context(), id, p)
		if err != nil {
			continue
		}
		// nas/x → x; agents/member-1/x → member-1/x
		inZip := strings.TrimPrefix(strings.TrimPrefix(p, "nas/"), "agents/")
		f, err := zw.CreateHeader(&zip.FileHeader{Name: inZip, Method: zip.Deflate, Modified: time.Now()})
		if err == nil {
			_, err = io.Copy(f, resp.Body)
		}
		resp.Body.Close()
		if err != nil {
			s.Log.Warn("zip run files", "run", id, "path", p, "err", err)
			return
		}
	}
}
