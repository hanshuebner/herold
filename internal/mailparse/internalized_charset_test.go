package mailparse

import (
	"bytes"
	"io"
	"testing"
)

// TestParse_InternalizedMarkerCharset pins when the
// X-Herold-Body-Modified marker makes the reader treat an HTML part as
// UTF-8 against its declared charset (re #622).
func TestParse_InternalizedMarkerCharset(t *testing.T) {
	const marker = "X-Herold-Body-Modified: image-internalization\r\n"
	const utf8Body = "<p>\xc3\xa4</p>"
	const asUTF8, asLatin = "<p>\u00e4</p>", "<p>\u00c3\u00a4</p>"
	html := func(hdr, charset, body string) string {
		return hdr + "Content-Type: text/html; charset=" + charset + "\r\n\r\n" + body
	}
	for _, tc := range []struct {
		name, raw, want, charset string
	}{
		{"marked latin-1 label", html(marker, "iso-8859-1", utf8Body), asUTF8, "utf-8"},
		{"marked windows-1252 label", html(marker, "windows-1252", utf8Body), asUTF8, "utf-8"},
		{"no marker", html("", "iso-8859-1", utf8Body), asLatin, "iso-8859-1"},
		{"other marker value", html("X-Herold-Body-Modified: other\r\n", "iso-8859-1", utf8Body), asLatin, "iso-8859-1"},
		{"marked, latin-1 bytes", html(marker, "iso-8859-1", "<p>\xe4</p>"), asUTF8, "iso-8859-1"},
		{"marked, ASCII bytes", html(marker, "iso-8859-1", "<p>a</p>"), "<p>a</p>", "iso-8859-1"},
		{"marked, UTF-8 label", html(marker, "utf-8", "<p>\xc3\x83\xc2\xa4</p>"), asLatin, "utf-8"},
		{"marked, text/plain", marker + "Content-Type: text/plain; charset=iso-8859-1\r\n\r\n" + utf8Body, asLatin, "iso-8859-1"},
		{"marker does not reach an enclosed message", marker + "Content-Type: message/rfc822\r\n\r\n" +
			html("", "iso-8859-1", utf8Body), asLatin, "iso-8859-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := Parse(bytes.NewReader([]byte(tc.raw)), NewParseOptions())
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			p := msg.Body
			if p.Enclosed != nil {
				p = p.Enclosed.Body
			}
			if p.Text != tc.want || p.Charset != tc.charset {
				t.Errorf("text=%q charset=%q, want %q %q", p.Text, p.Charset, tc.want, tc.charset)
			}
			if p.ContentType != "text/html" {
				return
			}
			src := []byte(tc.raw)
			if msg.Body.Enclosed != nil {
				return
			}
			rc, err := p.OpenBody(bytes.NewReader(src))
			if err != nil {
				t.Fatalf("OpenBody: %v", err)
			}
			defer rc.Close()
			if got, _ := io.ReadAll(rc); string(got) != tc.want {
				t.Errorf("OpenBody=%q, want %q", got, tc.want)
			}
		})
	}
}
