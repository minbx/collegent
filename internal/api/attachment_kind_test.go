package api

import (
	"net/http"
	"testing"
)

// A program or an archive is taken as it is; only documents and text are
// looked through for text (12-23: a zip was reported as unreadable).
func TestBinaryKind(t *testing.T) {
	zip := []byte("PK\x03\x04\x14\x00\x00\x00\x08\x00")
	for _, c := range []struct {
		name string
		data []byte
		want string
	}{
		{"setup.EXE", []byte("MZ\x90\x00\x03\x00"), "可执行程序"},
		{"a.zip", zip, "压缩包"},
		{"noext", zip, "二进制文件"},
		{"a.mp3", []byte("ID3\x03\x00\x00"), "音频"},
		{"report.docx", zip, ""}, // a document, though a zip inside
		{"scan.pdf", []byte("%PDF-1.7\x00"), ""},
		{"main.go", []byte("package main\n"), ""},
		{"gbk.txt", []byte{0xc4, 0xe3, 0xba, 0xc3, '\n'}, ""}, // 你好 in GBK
	} {
		if got := binaryKind(c.name, http.DetectContentType(c.data), c.data); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
