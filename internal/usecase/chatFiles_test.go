package usecase

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCleanFileName(t *testing.T) {
	long := strings.Repeat("я", 300)
	for in, want := range map[string]string{
		"Карта мира.png":    "Карта мира.png",
		`C:\Users\me\a.pdf`: "a.pdf",
		"../../etc/passwd":  "passwd",
		"a\r\nb.txt":        "ab.txt",
		"exe\u202egpj.scr":  "exegpj.scr",
		"bad\xffname.txt":   "badname.txt",
		"":                  "file",
		"..":                "..",
		"/":                 "file",
		long + ".pdf":       strings.Repeat("я", 251) + ".pdf",
		"x." + long:         "x." + strings.Repeat("я", 253),
	} {
		assert.Equal(t, want, cleanFileName(in), in)
	}
}

func TestDetectMIMEType(t *testing.T) {
	for _, c := range []struct{ name, head, want string }{
		{"a.MP3", "\xff\xfb\x90", "audio/mpeg"},
		{"rules.pdf", "%PDF-1.7", "application/pdf"},
		{"noext", "%PDF-1.7", "application/pdf"},
		{"page.html", "<html>", "text/html"},
		{"notes.txt", "hello", "text/plain"},
		{"empty", "", "text/plain"},
	} {
		assert.Equal(t, c.want, detectMIMEType(c.name, []byte(c.head)), c.name)
	}
}

func TestIsInlineType(t *testing.T) {
	for mime, want := range map[string]bool{
		"image/png": true, "audio/mpeg": true, "video/mp4": true,
		"image/svg+xml": false, "text/html": false, "text/xml": false, "application/pdf": false,
	} {
		assert.Equal(t, want, IsInlineType(mime), mime)
	}
}
