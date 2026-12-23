package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/store"
)

const (
	maxImageBytes = 5 << 20  // what the model APIs accept per image
	maxFileBytes  = 20 << 20 // documents
	maxTextChars  = 400000
)

var imageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// documents are parsed in the sandbox even when their bytes look like text.
var documents = []string{".pdf", ".docx", ".xlsx", ".xlsm", ".xls", ".html", ".htm"}

// uploadAttachment stores a file or image for the next message. Documents
// are converted to text here, once, in a throwaway sandbox.
func (s *Server) uploadAttachment(w http.ResponseWriter, r *http.Request, u auth.User) {
	c, ok := s.conversation(w, r, u)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFileBytes+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "Upload the file as a form")
		return
	}
	var name string
	var data []byte
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeErr(w, http.StatusRequestEntityTooLarge, "The file is larger than 20 MB")
			return
		}
		if part.FormName() != "file" {
			continue
		}
		name = strings.TrimSpace(path.Base(strings.ReplaceAll(part.FileName(), "\\", "/")))
		if data, err = io.ReadAll(io.LimitReader(part, maxFileBytes+1)); err != nil {
			writeErr(w, http.StatusRequestEntityTooLarge, "The file is larger than 20 MB")
			return
		}
		break
	}
	switch {
	case len(data) == 0:
		writeErr(w, http.StatusBadRequest, "The file is empty")
		return
	case len(data) > maxFileBytes:
		writeErr(w, http.StatusRequestEntityTooLarge, "The file is larger than 20 MB")
		return
	}
	if name == "" || name == "." || name == "/" {
		name = "file"
	}
	if r := []rune(name); len(r) > 120 {
		name = string(r[len(r)-120:])
	}

	n := store.NewAttachment{ConversationID: c.ID, CreatedBy: u.ID, Name: name, Data: data}
	sniffed := http.DetectContentType(data)
	if slices.Contains(imageTypes, sniffed) {
		if len(data) > maxImageBytes {
			writeErr(w, http.StatusRequestEntityTooLarge, "The image is larger than 5 MB")
			return
		}
		n.Kind, n.MIME, n.Info = core.AttachImage, sniffed, "图片"
	} else {
		n.Kind, n.MIME = core.AttachFile, sniffed
		if t := mime.TypeByExtension(strings.ToLower(path.Ext(name))); t != "" {
			n.MIME = t
		}
		if what := binaryKind(name, sniffed, data); what != "" {
			n.Info = what // taken as it is: there is no text to look for
		} else {
			n.Text, n.Info = s.extractText(r.Context(), name, data)
		}
	}
	a, err := s.Store.CreateAttachment(r.Context(), n)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

// binaryKinds names the common files that are not documents, by extension.
var binaryKinds = map[string]string{
	".zip": "压缩包", ".rar": "压缩包", ".7z": "压缩包", ".gz": "压缩包", ".tgz": "压缩包", ".tar": "压缩包", ".bz2": "压缩包", ".xz": "压缩包", ".zst": "压缩包",
	".exe": "可执行程序", ".dll": "程序库", ".so": "程序库", ".elf": "可执行程序", ".msi": "安装包", ".deb": "安装包", ".rpm": "安装包", ".apk": "安装包", ".jar": "Java 程序包",
	".iso": "磁盘映像", ".img": "磁盘映像", ".pcap": "网络抓包", ".pcapng": "网络抓包", ".sqlite": "数据库文件", ".db": "数据库文件",
}

// binaryKind says what a file is when it holds no text to give the model (an
// archive, a program); "" for documents and text. Such a file is handed on
// as it is: whoever has a computer can work with it.
func binaryKind(name, sniffed string, data []byte) string {
	ext := strings.ToLower(path.Ext(name))
	if slices.Contains(documents, ext) || (strings.HasPrefix(sniffed, "text/") && !bytes.Contains(data[:min(len(data), 8000)], []byte{0})) {
		return ""
	}
	if k := binaryKinds[ext]; k != "" {
		return k
	}
	switch kind, _, _ := strings.Cut(sniffed, "/"); kind {
	case "audio":
		return "音频"
	case "video":
		return "视频"
	case "image":
		return "图片文件"
	}
	return "二进制文件"
}

// extractText returns a document's text and a short description of it.
func (s *Server) extractText(ctx context.Context, name string, data []byte) (string, string) {
	ext := strings.ToLower(path.Ext(name))
	if !slices.Contains(documents, ext) && !bytes.Contains(data[:min(len(data), 8000)], []byte{0}) && utf8.Valid(data) {
		text := string(data)
		info := "文本"
		if r := []rune(text); len(r) > maxTextChars {
			text, info = string(r[:maxTextChars]), "文本（很长，只保留前 40 万字）"
		}
		return text, info
	}
	if s.Sandbox == nil {
		return "", "文件已收到，但读不出文字：沙箱服务没有配置"
	}
	ectx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	res, err := s.Sandbox.Extract(ectx, sandbox.ExtractRequest{Name: name, Data: data})
	switch {
	case err != nil:
		s.Log.Warn("extract attachment", "name", name, "err", err)
		return "", "文件已收到，但读不出文字：沙箱服务不可用"
	case res.Error != "":
		return "", "文件已收到，但读不出文字：" + res.Error
	}
	info := res.Info
	if res.Truncated {
		info += "（很长，只保留前 40 万字）"
	}
	return res.Text, info
}

// attachment loads an attachment the user may access (via its conversation).
func (s *Server) attachment(w http.ResponseWriter, r *http.Request, u auth.User) (store.AttachmentData, bool) {
	a, err := s.Store.GetAttachment(r.Context(), r.PathValue("id"))
	if err == nil {
		var c core.Conversation
		if c, _, err = s.Store.GetConversation(r.Context(), a.ConversationID); err == nil && c.CreatedBy != u.ID && u.Role != auth.RoleAdmin {
			err = store.ErrNotFound
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "Attachment not found")
		return a, false
	}
	if err != nil {
		s.internal(w, err)
		return a, false
	}
	return a, true
}

func (s *Server) attachmentRaw(w http.ResponseWriter, r *http.Request, u auth.User) {
	a, ok := s.attachment(w, r, u)
	if !ok {
		return
	}
	ct, disposition := "application/octet-stream", "attachment"
	if a.Kind == core.AttachImage && slices.Contains(imageTypes, a.MIME) {
		ct, disposition = a.MIME, "inline"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": a.Name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; sandbox")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("Content-Length", strconv.Itoa(len(a.Data)))
	_, _ = w.Write(a.Data)
}

func (s *Server) deleteAttachment(w http.ResponseWriter, r *http.Request, u auth.User) {
	a, ok := s.attachment(w, r, u)
	if !ok {
		return
	}
	removed, err := s.Store.DeleteUnsentAttachment(r.Context(), a.ID)
	if err != nil {
		s.internal(w, err)
		return
	}
	if !removed {
		writeErr(w, http.StatusConflict, "An attachment already sent cannot be deleted")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
