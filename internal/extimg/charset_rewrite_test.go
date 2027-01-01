package extimg

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding/charmap"

	"github.com/hanshuebner/herold/internal/mailparse"
)

// Synthetic prose with non-ASCII letters. It is long enough for a
// statistical charset detector to reach a verdict.
const (
	charsetProse = "Perälä veröffentlicht ein neues Album. Für die Hörer gibt es Grüße aus Jyväskylä und schöne Töne über Nacht."
	charsetLong  = charsetProse + " " + charsetProse
)

type charsetCase struct {
	name   string
	mime   string // charset parameter on the Content-Type, "" for none
	latin  bool   // true: the body bytes are Latin-1, otherwise UTF-8
	meta   string // <meta charset>, "" for none
	cte    string
	nested bool // multipart/mixed with a text/plain sibling and a text attachment
}

func charsetCases() []charsetCase {
	var out []charsetCase
	for _, mimeCS := range []string{"ISO-8859-1", "Windows-1252", "UTF-8", ""} {
		for _, latin := range []bool{false, true} {
			for _, meta := range []string{"", "utf-8", "iso-8859-1"} {
				for _, cte := range []string{"base64", "quoted-printable", "8bit"} {
					for _, nested := range []bool{false, true} {
						c := charsetCase{mime: mimeCS, latin: latin, meta: meta, cte: cte, nested: nested}
						c.name = fmt.Sprintf("mime=%s,latin=%v,meta=%s,cte=%s,nested=%v", mimeCS, latin, meta, cte, nested)
						out = append(out, c)
					}
				}
			}
		}
	}
	return out
}

func encodeCharsetBody(t *testing.T, s string, latin bool, cte string) string {
	t.Helper()
	b := []byte(s)
	if latin {
		var err error
		if b, err = charmap.ISO8859_1.NewEncoder().Bytes(b); err != nil {
			t.Fatalf("latin-1 encode: %v", err)
		}
	}
	switch cte {
	case "base64":
		enc := base64.StdEncoding.EncodeToString(b)
		var sb strings.Builder
		for len(enc) > 76 {
			sb.WriteString(enc[:76] + "\r\n")
			enc = enc[76:]
		}
		sb.WriteString(enc)
		return sb.String()
	case "quoted-printable":
		var buf bytes.Buffer
		w := quotedprintable.NewWriter(&buf)
		_, _ = w.Write(b)
		_ = w.Close()
		return buf.String()
	}
	return string(b)
}

func (c charsetCase) build(t *testing.T, imgURL string) []byte {
	t.Helper()
	meta := ""
	if c.meta != "" {
		meta = fmt.Sprintf(`<meta http-equiv="Content-Type" content="text/html; charset=%s">`, c.meta)
	}
	doc := "<html><head>" + meta + "</head><body><p>" + charsetLong +
		"</p><p>Ende&nbsp;</p><p>Schluss\u00a0</p><img src=\"" + imgURL + "\"></body></html>"
	param := ""
	if c.mime != "" {
		param = "; charset=" + c.mime
	}
	part := func(ctype, body, extra string) string {
		return "Content-Type: " + ctype + param + "\r\nContent-Transfer-Encoding: " + c.cte + "\r\n" + extra +
			"\r\n" + encodeCharsetBody(t, body, c.latin, c.cte) + "\r\n"
	}
	hdr := "From: sender@example.test\r\nTo: rcpt@example.test\r\n" +
		"Subject: =?UTF-8?Q?Per=C3=A4l=C3=A4?=\r\nMIME-Version: 1.0\r\n"
	if !c.nested {
		return []byte(hdr + part("text/html", doc, ""))
	}
	return []byte(hdr + "Content-Type: multipart/mixed; boundary=outer\r\n\r\n" +
		"--outer\r\n" + part("text/plain", charsetLong, "") +
		"--outer\r\n" + part("text/html", doc, "") +
		"--outer\r\n" + part("text/plain", "Anhang: "+charsetLong, "Content-Disposition: attachment; filename=n.txt\r\n") +
		"--outer--\r\n")
}

// jmapTexts returns what a JMAP client reads from raw: the character
// data of the HTML body and of every text/plain leaf, as mailparse (the
// source of Email/get bodyValues) decodes them.
func jmapTexts(t *testing.T, raw []byte) (htmlText string, plain []string) {
	t.Helper()
	msg, err := mailparse.Parse(bytes.NewReader(raw), mailparse.NewLenientParseOptions())
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var walk func(p mailparse.Part)
	walk = func(p mailparse.Part) {
		for _, ch := range p.Children {
			walk(ch)
		}
		switch strings.ToLower(p.ContentType) {
		case "text/html":
			z := html.NewTokenizer(strings.NewReader(p.Text))
			for {
				tt := z.Next()
				if tt == html.ErrorToken {
					break
				}
				if tt == html.TextToken {
					htmlText += string(z.Text())
				}
			}
		case "text/plain":
			plain = append(plain, strings.TrimRight(p.Text, "\r\n"))
		}
	}
	walk(msg.Body)
	return strings.TrimSpace(htmlText), plain
}

// TestRewrite_PreservesBodyCharacters checks that every path that
// re-serializes a stored message keeps the characters Email/get returns.
func TestRewrite_PreservesBodyCharacters(t *testing.T) {
	var broken atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes())
	}))
	defer srv.Close()
	cfg := testFetcherCfg(t, srv)
	ctx := context.Background()

	paths := []struct {
		name string
		run  func(t *testing.T, raw []byte) []byte
	}{
		{"streaming", func(t *testing.T, raw []byte) []byte {
			ra := bytes.NewReader(raw)
			// Delivery parses strictly and stores a message it
			// rejects unchanged.
			msg, err := mailparse.Parse(ra, mailparse.NewParseOptions())
			if err != nil {
				return raw
			}
			r, sum, err := InternalizeReader(ctx, ra, int64(len(raw)), msg, cfg, DKIMVerdict{})
			if declined(sum) {
				return raw
			}
			if err != nil || !sum.Modified {
				t.Fatalf("InternalizeReader: err=%v sum=%+v", err, sum)
			}
			out, err := io.ReadAll(r)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			return out
		}},
		{"buffered", func(t *testing.T, raw []byte) []byte {
			out, sum, err := Internalize(ctx, raw, cfg, DKIMVerdict{})
			if declined(sum) {
				return out
			}
			if err != nil || !sum.Modified {
				t.Fatalf("Internalize: err=%v sum=%+v", err, sum)
			}
			return out
		}},
		{"retry", func(t *testing.T, raw []byte) []byte {
			broken.Store(true)
			first, sum, err := Internalize(ctx, raw, cfg, DKIMVerdict{})
			broken.Store(false)
			if declined(sum) {
				return first
			}
			if err != nil || !sum.Modified || len(sum.FailedURLs) == 0 {
				t.Fatalf("Internalize (failing fetch): err=%v sum=%+v", err, sum)
			}
			out, res, err := RetryFailedImages(ctx, first, sum.FailedImageTemplate, sum.FailedURLs, cfg, DKIMVerdict{})
			if err != nil || !res.Modified {
				t.Fatalf("RetryFailedImages: err=%v res=%+v", err, res)
			}
			return out
		}},
	}

	for _, p := range paths {
		t.Run(p.name, func(t *testing.T) {
			for _, c := range charsetCases() {
				t.Run(c.name, func(t *testing.T) {
					raw := c.build(t, srv.URL+"/a.png")
					wantHTML, wantPlain := jmapTexts(t, raw)
					out := p.run(t, raw)
					// The rewrite declines a body whose bytes do not
					// match its declaration, and only that.
					mismatch := c.latin && (c.mime == "UTF-8" || (c.mime == "" && c.meta == "utf-8"))
					if bytes.Equal(out, raw) != mismatch {
						t.Errorf("unchanged=%v, want %v", bytes.Equal(out, raw), mismatch)
					}
					gotHTML, gotPlain := jmapTexts(t, out)
					// Whitespace between blocks is layout.
					norm := func(s string) string { return strings.Join(strings.Split(s, "\n"), "") }
					if norm(gotHTML) != norm(wantHTML) {
						t.Errorf("html text changed\n got %q\nwant %q", gotHTML, wantHTML)
					}
					for _, w := range wantPlain {
						found := false
						for _, g := range gotPlain {
							if strings.Contains(g, w) {
								found = true
							}
						}
						if !found {
							t.Errorf("text/plain lost\n got %q\nwant %q", gotPlain, w)
						}
					}
				})
			}
		})
	}
}

func declined(sum AuditSummary) bool {
	return strings.HasPrefix(sum.NotEligibleReason, "not rewritten")
}
