package extimg

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hanshuebner/herold/internal/mailparse"
)

// spliceCase is a message and the byte ranges that every rewrite path
// must carry over. IMG stands for the external image URL.
type spliceCase struct {
	name      string
	raw       string
	keep      []string
	unchanged bool // no path may rewrite the message
}

const htmlImg = "Content-Type: text/html\r\n\r\n<p>body</p><img src=\"IMG\">"

func mixed(parts ...string) string {
	return "From: a@example.test\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\n" +
		strings.Join(parts, "\r\n--b\r\n") + "\r\n--b--\r\n"
}

func spliceCases() []spliceCase {
	return []spliceCase{
		{name: "empty HTML part", raw: mixed("Content-Type: text/html\r\n\r\n", htmlImg),
			keep: []string{"--b\r\nContent-Type: text/html\r\n\r\n\r\n--b\r\n"}},
		{name: "LF part headers before a CRLF blank line",
			raw:  mixed(htmlImg, "Content-Type: text/plain\n\nFIRST\r\n\r\nSECOND"),
			keep: []string{"Content-Type: text/plain\n\nFIRST\r\n\r\nSECOND\r\n--b--"}},
		{name: "LF message headers before a CRLF blank line",
			raw:  "From: a@example.test\nContent-Type: text/html\n\n<img src=\"IMG\"><p>FIRST</p>\r\n\r\n<p>SECOND</p>\n",
			keep: []string{"From: a@example.test\n"}},
		{name: "HTML attachment",
			raw: mixed(htmlImg, "Content-Type: text/html; name=page.html\r\n"+
				"Content-Disposition: attachment; filename=page.html\r\n\r\n<IMG SRC='IMG'><P>kept as sent"),
			keep: []string{"Content-Type: text/html; name=page.html\r\nContent-Disposition: attachment; filename=page.html\r\n\r\n<IMG SRC='"}},
		{name: "only an HTML attachment", unchanged: true,
			raw: mixed("Content-Type: text/plain\r\n\r\nsee attached", "Content-Disposition: attachment\r\n"+htmlImg)},
		{name: "utf-7", unchanged: true,
			raw: mixed("Content-Type: text/html; charset=utf-7\r\n\r\nGr+APwA3w-e <img src=\"IMG\">")},
		{name: "unknown charset", unchanged: true,
			raw: mixed("Content-Type: text/html; charset=x-nonesuch\r\n\r\nplain <img src=\"IMG\">")},
		{name: "headers, multipart parameters, preamble and epilogue",
			raw: "from: a@example.test\r\nX-FOLDED: one\r\n\ttwo\r\nSUBJECT: s\r\nReceived: x\r\nReceived: y\r\n" +
				"Content-Type: multipart/related; type=\"text/html\"; start=\"<root@x>\";\r\n boundary=b\r\n\r\n" +
				"PREAMBLE\r\n--b\r\nContent-ID: <root@x>\r\nX-Part:  spaced \r\n" + htmlImg +
				"\r\n--b\r\nContent-Type: application/x-thing; protocol=\"p\"; micalg=sha1\r\n\r\n\x00\x01bytes\r\n--b--\r\nEPILOGUE\r\n",
			keep: []string{"from: a@example.test\r\nX-FOLDED: one\r\n\ttwo\r\nSUBJECT: s\r\nReceived: x\r\nReceived: y\r\n" +
				"Content-Type: multipart/related; type=\"text/html\"; start=\"<root@x>\";\r\n boundary=b\r\n",
				"PREAMBLE\r\n--b\r\n", "Content-ID: <root@x>\r\nX-Part:  spaced \r\n",
				"--b\r\nContent-Type: application/x-thing; protocol=\"p\"; micalg=sha1\r\n\r\n\x00\x01bytes\r\n", "--b--\r\nEPILOGUE\r\n"}},
		{name: "parts without headers",
			raw:  mixed(htmlImg, "\r\nHEADERLESS-BODY\r\n\r\nSECOND-PARA"),
			keep: []string{"--b\r\n\r\nHEADERLESS-BODY\r\n\r\nSECOND-PARA\r\n--b--"}},
		{name: "digest",
			raw:  mixed(htmlImg, "Content-Type: multipart/digest; boundary=d\r\n\r\n--d\r\n\r\nSubject: entry one\r\n\r\none\r\n--d--"),
			keep: []string{"Content-Type: multipart/digest; boundary=d\r\n\r\n--d\r\n\r\nSubject: entry one\r\n\r\none\r\n--d--"}},
		{name: "part with an unparseable header line",
			raw:  mixed(htmlImg, "garbage line\r\n\r\nKEEPME"),
			keep: []string{"--b\r\ngarbage line\r\n\r\nKEEPME\r\n--b--"}},
		{name: "signed subtree", unchanged: true,
			raw: mixed("Content-Type: multipart/signed; boundary=s; protocol=\"application/pgp-signature\"\r\n\r\n--s\r\n" +
				htmlImg + "\r\n--s\r\nContent-Type: application/pgp-signature\r\n\r\nsig\r\n--s--")},
		{name: "unclosed boundary", unchanged: true,
			raw: "Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\n" + htmlImg},
	}
}

// imageServer serves a PNG, and fails while the URL's path is marked down.
func imageServer(t *testing.T) (*httptest.Server, func(down string)) {
	var mu sync.Mutex
	var down string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if down != "" && strings.Contains(r.URL.Path, down) {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes())
	}))
	t.Cleanup(srv.Close)
	return srv, func(s string) { mu.Lock(); down = s; mu.Unlock() }
}

func TestRewrite_KeepsEverythingElse(t *testing.T) {
	srv, setDown := imageServer(t)
	cfg := testFetcherCfg(t, srv)
	ctx := context.Background()

	for _, c := range spliceCases() {
		raw := []byte(strings.ReplaceAll(c.raw, "IMG\"", srv.URL+"/a.png\""))
		raw = bytes.ReplaceAll(raw, []byte("SRC='IMG'"), []byte("SRC='"+srv.URL+"/a.png'"))
		check := func(t *testing.T, out []byte) {
			t.Helper()
			if c.unchanged {
				if !bytes.Equal(out, raw) {
					t.Fatalf("message was rewritten:\n%s", out)
				}
				return
			}
			if !bytes.Contains(out, []byte("X-Herold-Body-Modified")) || !bytes.Contains(out, []byte("cid:")) {
				t.Fatalf("message was not rewritten:\n%s", out)
			}
			for _, k := range c.keep {
				if !bytes.Contains(out, []byte(k)) {
					t.Errorf("lost %q in\n%s", k, out)
				}
			}
			if strings.Contains(c.raw, "SECOND</p>") && !strings.Contains(storedText(t, out), "<p>SECOND</p>") {
				t.Errorf("body cut:\n%s", out)
			}
			assertOtherLeavesKept(t, raw, out)
		}
		t.Run(c.name+"/streaming", func(t *testing.T) {
			src := bytes.NewReader(raw)
			msg, err := mailparse.Parse(src, mailparse.NewParseOptions())
			if err != nil {
				return // delivery stores a message it cannot parse as received
			}
			r, sum, err := InternalizeReader(ctx, src, int64(len(raw)), msg, cfg, DKIMVerdict{})
			if err != nil || strings.Contains(sum.ParseError, "panic") {
				t.Fatalf("err=%v sum=%+v", err, sum)
			}
			out, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			check(t, out)
		})
		t.Run(c.name+"/buffered", func(t *testing.T) {
			out, sum, err := Internalize(ctx, raw, cfg, DKIMVerdict{})
			if err != nil || strings.Contains(sum.ParseError, "panic") {
				t.Fatalf("err=%v sum=%+v", err, sum)
			}
			check(t, out)
		})
		t.Run(c.name+"/retry", func(t *testing.T) {
			setDown("a.png")
			first, sum, err := Internalize(ctx, raw, cfg, DKIMVerdict{})
			setDown("")
			if err != nil {
				t.Fatal(err)
			}
			if c.unchanged {
				check(t, first)
				return
			}
			out, res, err := RetryFailedImages(ctx, first, sum.FailedImageTemplate, sum.FailedURLs, cfg, DKIMVerdict{})
			if err != nil || !res.Modified {
				t.Fatalf("retry: err=%v res=%+v\n%s", err, res, first)
			}
			check(t, out)
		})
	}
}

// A retry works on its own output: one of two images succeeds on the
// first retry, the other on the second.
func TestRetry_OnItsOwnOutput(t *testing.T) {
	srv, setDown := imageServer(t)
	cfg := testFetcherCfg(t, srv)
	ctx := context.Background()
	raw := []byte(mixed("Content-Type: text/html\r\n\r\n<p>body</p><img src=\""+srv.URL+"/a.png\"><img src=\""+srv.URL+"/b.png\">",
		"Content-Type: text/plain\r\n\r\nKEEP"))

	setDown("png")
	out, sum, err := Internalize(ctx, raw, cfg, DKIMVerdict{})
	if err != nil {
		t.Fatal(err)
	}
	urls, tmpl := sum.FailedURLs, sum.FailedImageTemplate
	for _, down := range []string{"b.png", ""} {
		setDown(down)
		next, res, err := RetryFailedImages(ctx, out, tmpl, urls, cfg, DKIMVerdict{})
		if err != nil || !res.Modified {
			t.Fatalf("retry with %q down: err=%v res=%+v\n%s", down, err, res, out)
		}
		assertOtherLeavesKept(t, out, next)
		out, urls, tmpl = next, res.StillFailedURLs, res.NewTemplate
	}
	if len(urls) != 0 || strings.Contains(storedText(t, out), PlaceholderDataURI) {
		t.Fatalf("images left: %v\n%s", urls, out)
	}
	if n := bytes.Count(out, []byte("X-Herold-Body-Modified:")); n != 1 {
		t.Errorf("marker appears %d times", n)
	}
	if n := strings.Count(storedText(t, out), "cid:"); n < 2 {
		t.Errorf("cid references: %d", n)
	}
}

// assertOtherLeavesKept checks that the header and body bytes of every
// leaf of orig that is not an HTML body part occur in out.
func assertOtherLeavesKept(t *testing.T, orig, out []byte) {
	t.Helper()
	msg, err := mailparse.Parse(bytes.NewReader(orig), mailparse.NewLenientParseOptions())
	if err != nil {
		return
	}
	bodies := map[string]bool{}
	for _, lf := range collectHTMLLeaves(msg.Body, nil) {
		bodies[pathKey(lf.Path)] = true
	}
	var walk func(p mailparse.Part, path []int)
	walk = func(p mailparse.Part, path []int) {
		for i, c := range p.Children {
			walk(c, appendPath(path, i))
		}
		if len(p.Children) > 0 || bodies[pathKey(path)] {
			return
		}
		h, b, e := p.Span()
		if len(path) == 0 {
			h = b
		}
		if h >= 0 && b >= h && e >= b && e <= int64(len(orig)) && !bytes.Contains(out, orig[h:e]) {
			t.Errorf("part %v changed: %q", path, orig[h:e])
		}
	}
	walk(msg.Body, nil)
}

// FuzzRewrite feeds arbitrary messages to the rewrite: it never panics
// and never changes a leaf other than an HTML body part. Fetches are
// refused (https is required), so every rewrite placeholders its images
// without network access.
func FuzzRewrite(f *testing.F) {
	for _, c := range spliceCases() {
		f.Add([]byte(strings.ReplaceAll(c.raw, "IMG", "http://images.example/a.png")))
	}
	cfg := Config{Mode: ModeInternalize, RequireHTTPS: true, MaxPerMessageImages: 4}
	f.Fuzz(func(t *testing.T, raw []byte) {
		out, sum, err := Internalize(context.Background(), raw, cfg, DKIMVerdict{})
		if err != nil || strings.Contains(sum.ParseError, "panic") {
			t.Fatalf("err=%v sum=%+v", err, sum)
		}
		if !sum.Modified {
			if !bytes.Equal(out, raw) {
				t.Fatal("unmodified result differs")
			}
			return
		}
		assertOtherLeavesKept(t, raw, out)
	})
}
