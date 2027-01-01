package extimg

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hanshuebner/herold/internal/mailparse"
)

// TestRewrite_KeepsWholeLargeBody compares the ends of text and HTML
// bodies larger than the parser's default per-part text cap across every
// path that re-serializes a message (re #629).
func TestRewrite_KeepsWholeLargeBody(t *testing.T) {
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
	filler := strings.Repeat("<p>filler</p>\r\n", mailparse.DefaultMaxTextPartBytes/10)
	raw := []byte("From: a@example.test\r\nTo: b@example.test\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/alternative; boundary=b\r\n\r\n" +
		"--b\r\nContent-Type: text/plain\r\n\r\n" + filler + "PLAIN-END\r\n" +
		"--b\r\nContent-Type: text/html\r\n\r\n<img src=\"" + srv.URL + "/a.png\">\r\n" + filler + "<p>HTML-END</p>\r\n" +
		"--b--\r\n")

	check := func(t *testing.T, out []byte) {
		t.Helper()
		text := fullText(t, out)
		for _, end := range []string{"PLAIN-END", "HTML-END"} {
			if !strings.Contains(text, end) {
				t.Errorf("%s missing (%d bytes stored)", end, len(out))
			}
		}
	}
	stream := func(t *testing.T, msg mailparse.Message, src *bytes.Reader) ([]byte, AuditSummary) {
		t.Helper()
		r, sum, err := InternalizeReader(ctx, src, int64(len(raw)), msg, cfg, DKIMVerdict{})
		if err != nil {
			t.Fatalf("InternalizeReader: %v", err)
		}
		out, err := io.ReadAll(r)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		return out, sum
	}

	t.Run("capped parse leaves the message unchanged", func(t *testing.T) {
		src := bytes.NewReader(raw)
		msg, err := mailparse.Parse(src, mailparse.NewParseOptions())
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		out, sum := stream(t, msg, src)
		if sum.Modified || !bytes.Equal(out, raw) {
			t.Errorf("rewrote from a truncated body: modified=%v, %d bytes of %d", sum.Modified, len(out), len(raw))
		}
	})
	t.Run("over the rewrite limit", func(t *testing.T) {
		big := bytes.Replace(raw, []byte("<p>HTML-END</p>"),
			[]byte(strings.Repeat("<p>filler</p>\r\n", MaxRewriteHTMLBytes/15)+"<p>HTML-END</p>"), 1)
		out, sum, err := Internalize(ctx, big, cfg, DKIMVerdict{})
		if err != nil || sum.Modified || !bytes.Equal(out, big) {
			t.Errorf("err=%v modified=%v reason=%q", err, sum.Modified, sum.NotEligibleReason)
		}
	})
	t.Run("buffered", func(t *testing.T) {
		out, sum, err := Internalize(ctx, raw, cfg, DKIMVerdict{})
		if err != nil || !sum.Modified {
			t.Fatalf("Internalize: err=%v sum=%+v", err, sum)
		}
		check(t, out)
	})
	t.Run("retry", func(t *testing.T) {
		broken.Store(true)
		first, sum, err := Internalize(ctx, raw, cfg, DKIMVerdict{})
		broken.Store(false)
		if err != nil || len(sum.FailedURLs) == 0 {
			t.Fatalf("Internalize: err=%v sum=%+v", err, sum)
		}
		out, res, err := RetryFailedImages(ctx, first, sum.FailedImageTemplate, sum.FailedURLs, cfg, DKIMVerdict{})
		if err != nil || !res.Modified {
			t.Fatalf("RetryFailedImages: err=%v res=%+v", err, res)
		}
		check(t, out)
	})
}

// fullText decodes every text part of raw without the default cap.
func fullText(t *testing.T, raw []byte) string {
	t.Helper()
	opts := mailparse.NewLenientParseOptions()
	opts.MaxTextPartBytes = 3 * int64(len(raw))
	msg, err := mailparse.Parse(bytes.NewReader(raw), opts)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var sb strings.Builder
	var walk func(p mailparse.Part)
	walk = func(p mailparse.Part) {
		sb.WriteString(p.Text)
		for _, c := range p.Children {
			walk(c)
		}
	}
	walk(msg.Body)
	return sb.String()
}
