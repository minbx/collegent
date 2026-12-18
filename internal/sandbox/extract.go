package sandbox

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"
)

//go:embed assets/extract.py
var extractScript []byte

// ExtractRequest asks for the text of an uploaded document (PDF, Word,
// Excel, HTML, text in any common encoding). It is parsed in a throwaway
// sandbox, so a malicious file meets the same walls as agent code.
type ExtractRequest struct {
	Name   string `json:"name"`
	Data   []byte `json:"data"`
	Limits Limits `json:"limits"`
}

type ExtractResult struct {
	Text      string `json:"text"`
	Info      string `json:"info"`  // e.g. "PDF，12 页"
	Chars     int    `json:"chars"` // before truncation
	Truncated bool   `json:"truncated,omitempty"`
	Error     string `json:"error,omitempty"` // the file could not be read
}

var extPattern = regexp.MustCompile(`^\.[a-z0-9]{1,8}$`)

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (m *Manager) Extract(ctx context.Context, r ExtractRequest) (ExtractResult, error) {
	if len(r.Data) == 0 {
		return ExtractResult{}, fmt.Errorf("%w: empty file", ErrInvalid)
	}
	ext := strings.ToLower(path.Ext(r.Name))
	if !extPattern.MatchString(ext) {
		ext = ".bin"
	}
	w := Who{Run: newUUID(), Agent: "extractor", Access: AccessSolo}
	defer func() {
		_ = m.Release(context.Background(), w.Run)
		_ = os.RemoveAll(m.runDir(w.Run))
	}()
	lim := r.Limits
	lim.TimeoutSec = min(max(lim.TimeoutSec, 30), 120)
	lim.MemoryMB = max(lim.MemoryMB, 1024)
	if lim.DiskMB > 0 { // 0: no limit
		lim.DiskMB = max(lim.DiskMB, 200)
	}
	in := "input" + ext
	if _, err := m.Write(ctx, WriteRequest{Who: w, Limits: lim, Path: in, Data: r.Data}); err != nil {
		return ExtractResult{}, err
	}
	if _, err := m.Write(ctx, WriteRequest{Who: w, Limits: lim, Path: "extract.py", Data: extractScript}); err != nil {
		return ExtractResult{}, err
	}
	res, err := m.Exec(ctx, ExecRequest{Who: w, Limits: lim, Command: "python3 extract.py " + in + " out.txt"})
	if err != nil {
		return ExtractResult{}, err
	}
	var meta struct {
		OK        bool   `json:"ok"`
		Error     string `json:"error"`
		Info      string `json:"info"`
		Chars     int    `json:"chars"`
		Truncated bool   `json:"truncated"`
	}
	lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
	if json.Unmarshal([]byte(lines[len(lines)-1]), &meta) != nil {
		msg := "the extractor failed"
		if res.TimedOut {
			msg = "reading the file took too long"
		}
		return ExtractResult{Error: msg}, nil
	}
	if !meta.OK {
		return ExtractResult{Error: meta.Error}, nil
	}
	out, err := m.Read(ctx, ReadRequest{Who: w, Path: "out.txt", MaxBytes: 2 << 20})
	if err != nil {
		return ExtractResult{}, err
	}
	return ExtractResult{Text: out.Text, Info: meta.Info, Chars: meta.Chars, Truncated: meta.Truncated || out.Truncated}, nil
}
