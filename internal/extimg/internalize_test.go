package extimg

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jhillyerd/enmime"

	"github.com/hanshuebner/herold/internal/mailparse"
)

// pngBytes returns a tiny valid 1x1 PNG for tests. Real bytes; an
// image-content-type sniff confirms it.
func pngBytes() []byte {
	// Minimal 1x1 transparent PNG. Hand-assembled to avoid any
	// dependency on image/png at test time.
	return []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
		0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4,
		0x89, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9C, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D, 0xB4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44, 0xAE,
		0x42, 0x60, 0x82,
	}
}

// testFetcherCfg returns a Config wired to allow loopback (so the
// httptest.Server is reachable) and to hit the real loopback resolver
// directly. We cannot avoid the real network for httptest, so we
// flip AllowPrivate. The IPv4-mapped / TEST-NET / multicast guards
// remain active and exercised by the SSRF unit tests. Pass the
// httptest.Server (or nil) so the kernel-picked port is added to the
// allowlist; without this the SSRF guard refuses every test URL.
func testFetcherCfg(t *testing.T, srv *httptest.Server) Config {
	t.Helper()
	cfg := Config{
		Mode:                ModeInternalize,
		MaxPerImageBytes:    5 * 1024 * 1024,
		MaxPerMessageImages: 100,
		MaxPerMessageBytes:  50 * 1024 * 1024,
		ConcurrentFetches:   4,
		RequireHTTPS:        false, // httptest is plain http
		AllowPrivate:        true,  // allow 127.0.0.1 to reach httptest
		HostHeader:          "test.local",
	}
	if srv != nil {
		u, err := url.Parse(srv.URL)
		if err != nil {
			t.Fatalf("parse httptest URL: %v", err)
		}
		if p := u.Port(); p != "" {
			var n int
			fmt.Sscanf(p, "%d", &n)
			cfg.AllowedPorts = []int{n}
		}
	}
	cfg.resolveOptional()
	return cfg
}

// TestFetcher_OK serves a PNG and verifies a successful fetch.
func TestFetcher_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes())
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)
	// httptest binds to 127.0.0.1 — we exercise the AllowPrivate path.
	f := NewFetcher(cfg)
	r := f.Fetch(context.Background(), srv.URL+"/x.png")
	if r.Outcome != FetchOK {
		t.Fatalf("Outcome=%s reason=%q", r.Outcome, r.Reason)
	}
	if !bytes.Equal(r.Bytes, pngBytes()) {
		t.Fatalf("body bytes mismatch")
	}
	if r.ContentType != "image/png" {
		t.Fatalf("ContentType=%q", r.ContentType)
	}
}

// TestFetcher_TooLarge returns more bytes than MaxPerImageBytes.
func TestFetcher_TooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		// Write 200 KB of zeros — well above the 100 KB cap below.
		w.Write(make([]byte, 200_000))
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)
	cfg.MaxPerImageBytes = 100_000
	f := NewFetcher(cfg)
	r := f.Fetch(context.Background(), srv.URL+"/big")
	if r.Outcome != FetchTooLarge {
		t.Fatalf("Outcome=%s reason=%q", r.Outcome, r.Reason)
	}
}

// TestFetcher_NotImage refuses an HTML response.
func TestFetcher_NotImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<html>nope</html>"))
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)
	f := NewFetcher(cfg)
	r := f.Fetch(context.Background(), srv.URL+"/x")
	if r.Outcome != FetchNotImage {
		t.Fatalf("Outcome=%s reason=%q", r.Outcome, r.Reason)
	}
}

// TestFetcher_HTTP4xx categorises 404 etc.
func TestFetcher_HTTP4xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)
	f := NewFetcher(cfg)
	r := f.Fetch(context.Background(), srv.URL+"/x")
	if r.Outcome != FetchHTTP4xx || r.HTTPStatus != 404 {
		t.Fatalf("Outcome=%s status=%d", r.Outcome, r.HTTPStatus)
	}
}

// TestFetcher_RedirectBlocked refuses a 3xx to a denied destination.
// httptest.Server lives on 127.0.0.1; we issue a redirect to a
// TEST-NET-3 IP which is denied even when AllowPrivate=true.
func TestFetcher_RedirectBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://203.0.113.5/x.png")
		w.WriteHeader(302)
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)
	f := NewFetcher(cfg)
	r := f.Fetch(context.Background(), srv.URL+"/redirect")
	if r.Outcome != FetchBlockedSSRF {
		t.Fatalf("Outcome=%s reason=%q", r.Outcome, r.Reason)
	}
}

// TestFetcher_Empty refuses zero-length responses.
func TestFetcher_Empty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		// Write nothing.
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)
	f := NewFetcher(cfg)
	r := f.Fetch(context.Background(), srv.URL+"/empty")
	if r.Outcome != FetchEmpty {
		t.Fatalf("Outcome=%s reason=%q", r.Outcome, r.Reason)
	}
}

// TestInternalize_EndToEnd is the smoke test: deliver an HTML message
// referencing two external images, verify the rewritten body has cid:
// refs + inline parts, and verify the DKIM disposition.
func TestInternalize_EndToEnd(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes())
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)

	rawMsg := buildTestMessage(t, []string{
		srv.URL + "/a.png",
		srv.URL + "/b.png",
	})

	// Fake-DKIM verdict so the server-stamped header captures it.
	verdict := DKIMVerdict{Result: "pass", SigningDomain: "newsletter.example.com", Selector: "ml-2024"}

	out, sum, err := Internalize(context.Background(), rawMsg, cfg, verdict)
	if err != nil {
		t.Fatalf("Internalize: %v", err)
	}
	if !sum.Modified {
		t.Fatalf("expected Modified=true; %+v", sum)
	}
	if sum.Internalized != 2 {
		t.Fatalf("Internalized=%d, want 2", sum.Internalized)
	}
	if sum.Failed != 0 {
		t.Fatalf("Failed=%d, want 0; counts=%v", sum.Failed, sum.FailureCounts)
	}

	// Parse the rewritten message and verify the inline parts and HTML.
	env, err := enmime.ReadEnvelope(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("re-parse: %v", err)
	}
	// HTML body should reference cid: not the original URL.
	if strings.Contains(env.HTML, srv.URL) {
		t.Fatalf("rewritten HTML still references %s:\n%s", srv.URL, env.HTML)
	}
	if !strings.Contains(env.HTML, "cid:") {
		t.Fatalf("rewritten HTML missing cid: refs:\n%s", env.HTML)
	}
	// Should have at least 2 inline parts (the originally-attached
	// X-Logo plus the 2 fetched).
	if len(env.Inlines) < 2 {
		t.Fatalf("expected >=2 inline parts, got %d", len(env.Inlines))
	}
	// Server-stamped Authentication-Results.
	authRes := env.GetHeader("Authentication-Results")
	if !strings.Contains(authRes, "dkim=pass") {
		t.Fatalf("Authentication-Results missing dkim=pass: %q", authRes)
	}
	if !strings.Contains(authRes, "header.d=newsletter.example.com") {
		t.Fatalf("Authentication-Results missing signing domain: %q", authRes)
	}
	if !strings.Contains(authRes, "body modified for image-privacy rewrite") {
		t.Fatalf("Authentication-Results missing modification marker: %q", authRes)
	}
	// X-Herold-Body-Modified marker.
	if env.GetHeader("X-Herold-Body-Modified") != "image-internalization" {
		t.Fatalf("missing X-Herold-Body-Modified marker")
	}
	// DKIM-Signature stripped.
	if env.GetHeader("DKIM-Signature") != "" {
		t.Fatalf("DKIM-Signature should be stripped: %q", env.GetHeader("DKIM-Signature"))
	}
}

// TestInternalize_Passthrough returns the original bytes unchanged.
func TestInternalize_Passthrough(t *testing.T) {
	cfg := testFetcherCfg(t, nil)
	cfg.Mode = ModePassthrough
	raw := buildTestMessage(t, []string{"https://example.com/a.png"})
	out, sum, err := Internalize(context.Background(), raw, cfg, DKIMVerdict{})
	if err != nil {
		t.Fatalf("Internalize: %v", err)
	}
	if sum.Modified {
		t.Fatalf("passthrough should not modify")
	}
	if !bytes.Equal(out, raw) {
		t.Fatalf("passthrough output should equal input")
	}
}

// TestInternalize_NoHTML returns bytes unchanged when there's no HTML
// body to rewrite.
func TestInternalize_NoHTML(t *testing.T) {
	cfg := testFetcherCfg(t, nil)
	body := "From: a@example.com\r\nTo: b@example.com\r\nSubject: plain\r\n\r\nplain text only.\r\n"
	out, sum, err := Internalize(context.Background(), []byte(body), cfg, DKIMVerdict{})
	if err != nil {
		t.Fatalf("Internalize: %v", err)
	}
	if sum.Modified {
		t.Fatalf("plain message should not be modified")
	}
	if !bytes.Equal(out, []byte(body)) {
		t.Fatalf("plain message should pass through")
	}
}

// TestInternalize_FailedFetchPlaceholdered covers REQ-EXTIMG-BG-14:
// when every fetch fails, the failed URLs are replaced with the
// inline placeholder data URI in the stored body. Pre-BG-14 the
// original URLs were preserved; BG-14 trades user-recoverability of
// images for permanent privacy guarantees against origins that won't
// serve the operator's IP (e.g. CF Bot-Fight gating).
func TestInternalize_FailedFetchPlaceholdered(t *testing.T) {
	// Pick an unreachable port — connect refused → fetch fails.
	cfg := testFetcherCfg(t, nil)
	// Drop timeouts so the test isn't slow.
	cfg.PerImageConnectTimeout = 200 * time.Millisecond
	cfg.PerImageTotalTimeout = 500 * time.Millisecond
	cfg.PerMessageTimeout = 2 * time.Second

	// Bind a port then close it — guarantees connection refused on
	// loopback. Doing it after-the-fact also avoids httptest's
	// keep-alive complications.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().(*net.TCPAddr)
	l.Close()
	url := fmt.Sprintf("http://127.0.0.1:%d/missing.png", addr.Port)

	raw := buildTestMessage(t, []string{url})
	out, sum, err := Internalize(context.Background(), raw, cfg, DKIMVerdict{})
	if err != nil {
		t.Fatalf("Internalize: %v", err)
	}
	if sum.Internalized != 0 {
		t.Fatalf("expected no internalization, got %d", sum.Internalized)
	}
	if sum.Failed != 1 {
		t.Fatalf("expected 1 failed fetch, got %d", sum.Failed)
	}
	if sum.Placeholdered != 1 {
		t.Fatalf("expected Placeholdered=1, got %d", sum.Placeholdered)
	}
	if !sum.Modified {
		t.Fatalf("Modified must be true: body was placeholderified")
	}
	// The original URL must NOT appear in the rewritten body.
	if strings.Contains(storedText(t, out), url) {
		t.Fatalf("original URL leaked into rewritten body: %q", url)
	}
	// The placeholder must appear.
	if !strings.Contains(storedText(t, out), PlaceholderDataURI) {
		t.Fatalf("placeholder data URI not found in rewritten body")
	}
}

// TestInternalize_PartialSuccessPlaceholdersFailures covers the
// mixed case (some fetches succeed, some fail) — the original report
// behind REQ-EXTIMG-BG-14: t3125 had 3 attachments internalized and
// 15 spacer.png URLs that the origin 403'd. Successful fetches
// become cid: refs; failures become placeholders.
func TestInternalize_PartialSuccessPlaceholdersFailures(t *testing.T) {
	// One reachable httptest server returns a valid PNG; the failing
	// URL points at a closed loopback port.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		// Smallest valid PNG (1x1 transparent).
		w.Write([]byte{
			0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
			0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
			0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
			0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4,
			0x89, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x44, 0x41,
			0x54, 0x78, 0x9C, 0x62, 0x00, 0x01, 0x00, 0x00,
			0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D, 0xB4, 0x00,
			0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44, 0xAE,
			0x42, 0x60, 0x82,
		})
	}))
	defer srv.Close()
	cfg := testFetcherCfg(t, srv)
	cfg.PerImageConnectTimeout = 200 * time.Millisecond
	cfg.PerImageTotalTimeout = 500 * time.Millisecond
	cfg.PerMessageTimeout = 2 * time.Second

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().(*net.TCPAddr)
	l.Close()
	failURL := fmt.Sprintf("http://127.0.0.1:%d/missing.png", addr.Port)

	raw := buildTestMessage(t, []string{srv.URL + "/ok.png", failURL})
	out, sum, err := Internalize(context.Background(), raw, cfg, DKIMVerdict{})
	if err != nil {
		t.Fatalf("Internalize: %v", err)
	}
	if sum.Internalized != 1 {
		t.Fatalf("Internalized: want 1, got %d", sum.Internalized)
	}
	if sum.Failed != 1 {
		t.Fatalf("Failed: want 1, got %d", sum.Failed)
	}
	if sum.Placeholdered != 1 {
		t.Fatalf("Placeholdered: want 1, got %d", sum.Placeholdered)
	}
	if !sum.Modified {
		t.Fatalf("Modified must be true")
	}
	// The failing URL must be gone.
	if strings.Contains(storedText(t, out), failURL) {
		t.Fatalf("failing URL %q survived in rewritten body", failURL)
	}
	// The placeholder must be present (for the failing URL).
	if !strings.Contains(storedText(t, out), PlaceholderDataURI) {
		t.Fatalf("placeholder data URI not found in rewritten body")
	}
	// At least one cid: should be present (for the successful URL).
	if !strings.Contains(storedText(t, out), "cid:") {
		t.Fatalf("expected at least one cid: reference, got body: %q", string(out)[:min(400, len(out))])
	}
}

// TestInternalize_BlockedHostNotFetched verifies the SSRF guard
// applies through the orchestrator. A message referencing
// http://127.0.0.1/x — with AllowPrivate=false — must fail the fetch.
func TestInternalize_BlockedHostNotFetched(t *testing.T) {
	cfg := testFetcherCfg(t, nil)
	cfg.AllowPrivate = false

	raw := buildTestMessage(t, []string{"http://127.0.0.1/admin"})
	_, sum, err := Internalize(context.Background(), raw, cfg, DKIMVerdict{})
	if err != nil {
		t.Fatalf("Internalize: %v", err)
	}
	if sum.Internalized != 0 {
		t.Fatalf("expected no internalization for SSRF-blocked URL")
	}
	if sum.FailureCounts[FetchBlockedSSRF] != 1 {
		t.Fatalf("expected 1 blocked_ssrf, got %v", sum.FailureCounts)
	}
}

// TestInternalize_RealResolver_DenyExternal_TestNET3 exercises the
// real-resolver path inside DialContext (not just literals). Use the
// fakeResolver-injected guard? Internalize builds its own; we
// substitute via the http URL containing a dotted IP literal — which
// still goes through DialContext's literal-IP branch. That's tested
// in SSRF unit tests; here we make sure the orchestrator surfaces it.
func TestInternalize_RealResolver_DenyExternal_TestNET3(t *testing.T) {
	cfg := testFetcherCfg(t, nil)
	cfg.AllowPrivate = true // does NOT reach TEST-NET-3 ranges
	raw := buildTestMessage(t, []string{"http://203.0.113.5/x.png"})
	_, sum, err := Internalize(context.Background(), raw, cfg, DKIMVerdict{})
	if err != nil {
		t.Fatalf("Internalize: %v", err)
	}
	if sum.FailureCounts[FetchBlockedSSRF] != 1 {
		t.Fatalf("expected blocked_ssrf for TEST-NET-3, got %v", sum.FailureCounts)
	}
}

// buildTestMessage builds a multipart/alternative + multipart/related
// inbound message referencing the supplied external URLs in the HTML
// body. The plain-text part is preserved (we want to verify it
// survives the rewrite). One pre-existing inline part with
// Content-ID "logo@h" tests the inline-preservation path.
func buildTestMessage(t *testing.T, urls []string) []byte {
	t.Helper()
	var imgs strings.Builder
	for _, u := range urls {
		imgs.WriteString(`<img src="`)
		imgs.WriteString(u)
		imgs.WriteString(`">`)
	}
	html := `<html><body>Hello.<br>` + imgs.String() +
		`<img src="cid:logo@h"></body></html>`
	plain := "Hello (text fallback).\n"
	logo := pngBytes()

	b := enmime.Builder().
		From("Sender", "alice@example.com").
		To("Recipient", "bob@example.com").
		Subject("test message").
		Date(time.Date(2026, 5, 8, 12, 0, 0, 0, time.UTC)).
		Text([]byte(plain)).
		HTML([]byte(html)).
		AddInline(logo, "image/png", "logo.png", "logo@h").
		// Pretend an inbound DKIM signature; we want to confirm it is
		// stripped on the rewritten output.
		Header("DKIM-Signature", "v=1; a=rsa-sha256; d=example.com; s=2024; bh=abc; b=def").
		Header("Authentication-Results", "ingress; dkim=pass header.d=example.com").
		Header("List-Id", "<test.example.com>")
	part, err := b.Build()
	if err != nil {
		t.Fatalf("build test msg: %v", err)
	}
	var buf bytes.Buffer
	if err := part.Encode(&buf); err != nil {
		t.Fatalf("encode test msg: %v", err)
	}
	return buf.Bytes()
}

// TestInternalizeReader_AttachmentPassThrough proves the streaming
// path (Phase 2c, REQ-STORE-17/19): a message with a large attachment
// and an HTML part with an external image internalizes the HTML while
// streaming the attachment verbatim — the attachment bytes in the
// output are byte-identical to those in the original message.
//
// Key invariants verified:
//   - The HTML part has cid: references (no original URL).
//   - The DKIM-Signature header is stripped.
//   - Authentication-Results and X-Herold-Body-Modified are present.
//   - sum.Modified == true, Internalized == 1.
//   - Attachment decoded bytes == original: the streaming path passes raw
//     CTE-encoded bytes through without decode+re-encode.
func TestInternalizeReader_AttachmentPassThrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes())
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)

	// Build a message: multipart/mixed with an HTML body (external img)
	// and a 128 KB attachment. The attachment serves as the proof that
	// InternalizeReader streams it without materialising in RAM.
	attachBytes := make([]byte, 128*1024)
	for i := range attachBytes {
		attachBytes[i] = byte(i % 251)
	}

	imgURL := srv.URL + "/logo.png"
	htmlBody := `<html><body><img src="` + imgURL + `"></body></html>`

	b := enmime.Builder().
		From("Sender", "alice@example.com").
		To("Recipient", "bob@example.com").
		Subject("streaming attachment test").
		Date(time.Date(2026, 5, 8, 12, 0, 0, 0, time.UTC)).
		HTML([]byte(htmlBody)).
		AddAttachment(attachBytes, "application/octet-stream", "big.bin").
		Header("DKIM-Signature", "v=1; a=rsa-sha256; d=example.com; s=2024; bh=abc; b=def").
		Header("List-Id", "<streaming-test.example.com>")
	part, err := b.Build()
	if err != nil {
		t.Fatalf("build test msg: %v", err)
	}
	var msgBuf bytes.Buffer
	if err := part.Encode(&msgBuf); err != nil {
		t.Fatalf("encode test msg: %v", err)
	}
	raw := msgBuf.Bytes()

	// Parse with mailparse (mirrors the deliver.go path).
	parsedMsg, perr := mailparse.Parse(bytes.NewReader(raw), mailparse.NewParseOptions())
	if perr != nil {
		t.Fatalf("mailparse.Parse: %v", perr)
	}

	verdict := DKIMVerdict{Result: "pass", SigningDomain: "example.com", Selector: "2024"}
	outReader, sum, ierr := InternalizeReader(
		context.Background(),
		bytes.NewReader(raw),
		int64(len(raw)),
		parsedMsg,
		cfg,
		verdict,
	)
	if ierr != nil {
		t.Fatalf("InternalizeReader: %v", ierr)
	}
	if !sum.Modified {
		t.Fatalf("expected Modified=true; sum=%+v", sum)
	}
	if sum.Internalized != 1 {
		t.Fatalf("Internalized=%d, want 1", sum.Internalized)
	}

	outBytes, err := io.ReadAll(outReader)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if len(outBytes) == 0 {
		t.Fatal("output is empty")
	}

	// Parse the rewritten message with enmime to inspect its structure.
	env, err := enmime.ReadEnvelope(bytes.NewReader(outBytes))
	if err != nil {
		t.Fatalf("re-parse rewritten message: %v", err)
	}

	// HTML must reference cid:, not the original URL.
	if strings.Contains(env.HTML, imgURL) {
		t.Errorf("rewritten HTML still contains original URL %q", imgURL)
	}
	if !strings.Contains(env.HTML, "cid:") {
		t.Errorf("rewritten HTML missing cid: reference; HTML=%q", env.HTML)
	}

	// DKIM-Signature must be stripped (cfg.DKIM == DKIMStrip default).
	if env.GetHeader("DKIM-Signature") != "" {
		t.Errorf("DKIM-Signature not stripped: %q", env.GetHeader("DKIM-Signature"))
	}

	// Server-stamped headers must be present.
	authRes := env.GetHeader("Authentication-Results")
	if !strings.Contains(authRes, "dkim=pass") {
		t.Errorf("Authentication-Results missing dkim=pass: %q", authRes)
	}
	if env.GetHeader("X-Herold-Body-Modified") != "image-internalization" {
		t.Errorf("X-Herold-Body-Modified missing or wrong: %q", env.GetHeader("X-Herold-Body-Modified"))
	}

	// Non-DKIM custom headers must survive the rewrite.
	if env.GetHeader("List-Id") != "<streaming-test.example.com>" {
		t.Errorf("List-Id not preserved: %q", env.GetHeader("List-Id"))
	}

	// Attachment must be byte-identical to the original (REQ-STORE-17/19).
	// The streaming path passes raw CTE-encoded bytes verbatim; enmime
	// decodes the same bytes back. Any decode+re-encode cycle (as the old
	// enmime Builder path did) would produce equivalent but non-identical
	// bytes (different base64 line lengths, padding, etc.).
	if len(env.Attachments) != 1 {
		t.Fatalf("expected 1 attachment, got %d", len(env.Attachments))
	}
	if !bytes.Equal(env.Attachments[0].Content, attachBytes) {
		n := min(64, len(env.Attachments[0].Content))
		t.Errorf("attachment bytes differ from original (first %d bytes: orig=%x got=%x)",
			n, attachBytes[:n], env.Attachments[0].Content[:n])
	}
}

// TestInternalize_MalformedServerContentType_MailparseSeesValidImageType
// covers issue #324: a remote server answering a malformed
// "Content-Type: image/" (empty subtype) header must not have that
// header written verbatim onto the rebuilt inline part. Re-parses the
// rebuilt message with internal/mailparse -- herold's own parser,
// which the IMAP/JMAP/webmail read paths use -- and confirms the
// internalized part reports ContentType "image/png", not the
// RFC 2045 §5.2 default ("text/plain") that an unparseable
// Content-Type header produces (internal/mailparse/parse.go:399-403).
// Pre-fix this fails: mailparse.Parse reports "text/plain" for the
// image part, exactly the "downstream treats the payload as body
// text" defect from the issue.
func TestInternalize_MalformedServerContentType_MailparseSeesValidImageType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/")
		w.Write(pngBytes())
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)
	raw := buildTestMessage(t, []string{srv.URL + "/x.png"})

	out, sum, err := Internalize(context.Background(), raw, cfg, DKIMVerdict{})
	if err != nil {
		t.Fatalf("Internalize: %v", err)
	}
	if sum.Internalized != 1 {
		t.Fatalf("Internalized=%d, want 1; sum=%+v", sum.Internalized, sum)
	}

	parsed, perr := mailparse.Parse(bytes.NewReader(out), mailparse.NewParseOptions())
	if perr != nil {
		t.Fatalf("mailparse.Parse(rebuilt): %v", perr)
	}
	part := findPartByContentIDSuffix(t, parsed.Body, "@herold")
	if part.ContentType != "image/png" {
		t.Fatalf("internalized part ContentType=%q, want image/png (mailparse must not fall back to the RFC2045 text/plain default)", part.ContentType)
	}
}

// TestInternalize_SharedImageAcrossHTMLRepresentations covers the
// issue #324 duplicate-Content-ID observation (production message
// 3400 showed the same freshly-minted Content-ID on two sibling
// parts). Builds a multipart/related whose first child is a
// multipart/alternative (text/plain + text/html, the html
// referencing a remote image) and whose second child is a sibling
// top-level text/html referencing the *same* remote image URL --
// the structure described in the issue.
//
// enmime's Envelope construction only ever populates env.HTML from
// the first HTML-shaped part it finds (DepthMatchFirst), so
// Internalize's candidate extraction, fetch, and CID-minting only
// ever see one HTML source: this pins that the rebuilt message
// carries exactly one part with a freshly-minted "@herold"
// Content-ID -- the internalizer does not double-write a shared
// image under two parts sharing one Content-ID.
func TestInternalize_SharedImageAcrossHTMLRepresentations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes())
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)
	imgURL := srv.URL + "/shared.png"
	raw := []byte("From: alice@example.com\r\n" +
		"To: bob@example.com\r\n" +
		"Subject: dup test\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/related; boundary=\"REL\"\r\n" +
		"\r\n" +
		"--REL\r\n" +
		"Content-Type: multipart/alternative; boundary=\"ALT\"\r\n" +
		"\r\n" +
		"--ALT\r\n" +
		"Content-Type: text/plain\r\n" +
		"\r\n" +
		"plain fallback\r\n" +
		"--ALT\r\n" +
		"Content-Type: text/html\r\n" +
		"\r\n" +
		"<html><body><img src=\"" + imgURL + "\"></body></html>\r\n" +
		"--ALT--\r\n" +
		"--REL\r\n" +
		"Content-Type: text/html\r\n" +
		"\r\n" +
		"<html><body>top-level dup <img src=\"" + imgURL + "\"></body></html>\r\n" +
		"--REL--\r\n")

	out, sum, err := Internalize(context.Background(), raw, cfg, DKIMVerdict{})
	if err != nil {
		t.Fatalf("Internalize: %v", err)
	}
	if !sum.Modified {
		t.Fatalf("expected Modified=true; sum=%+v", sum)
	}
	if sum.Internalized != 1 {
		t.Fatalf("Internalized=%d, want 1 (one unique remote URL, deduplicated by extractCandidates); sum=%+v", sum.Internalized, sum)
	}

	parsed, perr := mailparse.Parse(bytes.NewReader(out), mailparse.NewParseOptions())
	if perr != nil {
		t.Fatalf("mailparse.Parse(rebuilt): %v", perr)
	}
	cids := collectContentIDsWithSuffix(parsed.Body, "@herold")
	if len(cids) != 1 {
		t.Fatalf("found %d parts with a freshly-minted Content-ID, want exactly 1; cids=%v", len(cids), cids)
	}
}

// findPartByContentIDSuffix walks the part tree depth-first and
// returns the first part whose Content-ID header contains suffix.
// Fails the test if none is found.
func findPartByContentIDSuffix(t *testing.T, root mailparse.Part, suffix string) mailparse.Part {
	t.Helper()
	var found *mailparse.Part
	var walk func(p mailparse.Part)
	walk = func(p mailparse.Part) {
		if found != nil {
			return
		}
		if strings.Contains(p.Headers.Get("Content-ID"), suffix) {
			pp := p
			found = &pp
			return
		}
		for _, c := range p.Children {
			walk(c)
		}
	}
	walk(root)
	if found == nil {
		t.Fatalf("no part found with Content-ID containing %q", suffix)
	}
	return *found
}

// collectContentIDsWithSuffix walks the part tree and returns every
// Content-ID header value (raw, as stored) whose value contains
// suffix.
func collectContentIDsWithSuffix(root mailparse.Part, suffix string) []string {
	var out []string
	var walk func(p mailparse.Part)
	walk = func(p mailparse.Part) {
		if cid := p.Headers.Get("Content-ID"); strings.Contains(cid, suffix) {
			out = append(out, cid)
		}
		for _, c := range p.Children {
			walk(c)
		}
	}
	walk(root)
	return out
}

// collectHTMLLeafTexts walks the part tree and returns the decoded Text
// of every text/html leaf.
func collectHTMLLeafTexts(root mailparse.Part) []string {
	var out []string
	var walk func(p mailparse.Part)
	walk = func(p mailparse.Part) {
		if len(p.Children) == 0 {
			if strings.EqualFold(p.ContentType, "text/html") {
				out = append(out, p.Text)
			}
			return
		}
		for _, c := range p.Children {
			walk(c)
		}
	}
	walk(root)
	return out
}

// sharedImageRelatedHTML builds the issue #324 ticket shape: a
// multipart/related whose first child is a multipart/alternative
// (text/plain + text/html referencing imgURL) and whose second child
// is a sibling top-level text/html also referencing imgURL. Both HTML
// leaves sit under the same enclosing multipart/related.
func sharedImageRelatedHTML(imgURL string) []byte {
	return []byte("From: alice@example.com\r\n" +
		"To: bob@example.com\r\n" +
		"Subject: dup test\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/related; boundary=\"REL\"\r\n" +
		"\r\n" +
		"--REL\r\n" +
		"Content-Type: multipart/alternative; boundary=\"ALT\"\r\n" +
		"\r\n" +
		"--ALT\r\n" +
		"Content-Type: text/plain\r\n" +
		"\r\n" +
		"plain fallback\r\n" +
		"--ALT\r\n" +
		"Content-Type: text/html\r\n" +
		"\r\n" +
		"<html><body><img src=\"" + imgURL + "\"></body></html>\r\n" +
		"--ALT--\r\n" +
		"--REL\r\n" +
		"Content-Type: text/html\r\n" +
		"\r\n" +
		"<html><body>top-level dup <img src=\"" + imgURL + "\"></body></html>\r\n" +
		"--REL--\r\n")
}

// sharedImageDisjointSubtreesHTML builds a second shape where the two
// HTML leaves referencing the same remote image are NOT enclosed by
// any multipart/related: a multipart/mixed with two sibling
// text/html children, no related container anywhere in the tree.
func sharedImageDisjointSubtreesHTML(imgURL string) []byte {
	return []byte("From: alice@example.com\r\n" +
		"To: bob@example.com\r\n" +
		"Subject: dup test disjoint\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"MIX\"\r\n" +
		"\r\n" +
		"--MIX\r\n" +
		"Content-Type: text/html\r\n" +
		"\r\n" +
		"<html><body>leaf one <img src=\"" + imgURL + "\"></body></html>\r\n" +
		"--MIX\r\n" +
		"Content-Type: text/html\r\n" +
		"\r\n" +
		"<html><body>leaf two <img src=\"" + imgURL + "\"></body></html>\r\n" +
		"--MIX--\r\n")
}

// assertOneImageResolvedByEveryHTMLLeaf re-parses out with mailparse
// and asserts: exactly one part carries a freshly-minted ("@herold")
// Content-ID, and every text/html leaf in the tree that originally
// referenced imgURL now contains a cid: reference to that same id
// (issue #324: an image is emitted exactly once and every referencing
// leaf resolves to it).
func assertOneImageResolvedByEveryHTMLLeaf(t *testing.T, out []byte, wantReferencingLeaves int) {
	t.Helper()
	parsed, perr := mailparse.Parse(bytes.NewReader(out), mailparse.NewParseOptions())
	if perr != nil {
		t.Fatalf("mailparse.Parse(rebuilt): %v\n--- rebuilt ---\n%s", perr, out)
	}
	cids := collectContentIDsWithSuffix(parsed.Body, "@herold")
	if len(cids) != 1 {
		t.Fatalf("found %d parts with a freshly-minted Content-ID, want exactly 1; cids=%v\n--- rebuilt ---\n%s", len(cids), cids, out)
	}
	cid := strings.Trim(cids[0], "<>")

	texts := collectHTMLLeafTexts(parsed.Body)
	resolved := 0
	for _, txt := range texts {
		if strings.Contains(txt, "cid:"+cid) {
			resolved++
		}
	}
	if resolved != wantReferencingLeaves {
		t.Fatalf("HTML leaves resolving to cid:%s = %d, want %d (leaves=%v)", cid, resolved, wantReferencingLeaves, texts)
	}
}

// TestInternalizeReader_SharedImageAcrossHTMLRepresentations covers
// the issue #324 duplicate-Content-ID defect on the streaming
// delivery path (the one production message 3400 actually goes
// through: internal/protosmtp/deliver.go calls InternalizeReader, not
// the non-streaming Internalize). Pre-fix, buildMultipartBody emitted
// the fetched image once per HTML leaf found by buildHTMLChildBlock
// plus once more at the enclosing multipart/related, producing THREE
// parts sharing one minted Content-ID. Post-fix: exactly one image
// part, referenced by both HTML leaves.
func TestInternalizeReader_SharedImageAcrossHTMLRepresentations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes())
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)
	imgURL := srv.URL + "/shared.png"
	raw := sharedImageRelatedHTML(imgURL)

	parsedMsg, perr := mailparse.Parse(bytes.NewReader(raw), mailparse.NewParseOptions())
	if perr != nil {
		t.Fatalf("mailparse.Parse: %v", perr)
	}

	outReader, sum, err := InternalizeReader(context.Background(), bytes.NewReader(raw), int64(len(raw)), parsedMsg, cfg, DKIMVerdict{})
	if err != nil {
		t.Fatalf("InternalizeReader: %v", err)
	}
	if !sum.Modified {
		t.Fatalf("expected Modified=true; sum=%+v", sum)
	}
	if sum.Internalized != 1 {
		t.Fatalf("Internalized=%d, want 1 (one unique remote URL); sum=%+v", sum.Internalized, sum)
	}
	out, rerr := io.ReadAll(outReader)
	if rerr != nil {
		t.Fatalf("read output: %v", rerr)
	}

	assertOneImageResolvedByEveryHTMLLeaf(t, out, 2)
}

// TestInternalizeReader_SharedImageAcrossDisjointSubtrees covers the
// shape where the HTML leaves referencing the same image are NOT
// under one common multipart/related container (a multipart/mixed
// with two sibling text/html children, no related anywhere): the
// lowest common ancestor (the mixed container, i.e. the message root)
// is not itself multipart/related, so the fix must wrap it in a
// synthetic one rather than emit per-leaf.
func TestInternalizeReader_SharedImageAcrossDisjointSubtrees(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes())
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)
	imgURL := srv.URL + "/shared.png"
	raw := sharedImageDisjointSubtreesHTML(imgURL)

	parsedMsg, perr := mailparse.Parse(bytes.NewReader(raw), mailparse.NewParseOptions())
	if perr != nil {
		t.Fatalf("mailparse.Parse: %v", perr)
	}

	outReader, sum, err := InternalizeReader(context.Background(), bytes.NewReader(raw), int64(len(raw)), parsedMsg, cfg, DKIMVerdict{})
	if err != nil {
		t.Fatalf("InternalizeReader: %v", err)
	}
	if !sum.Modified {
		t.Fatalf("expected Modified=true; sum=%+v", sum)
	}
	if sum.Internalized != 1 {
		t.Fatalf("Internalized=%d, want 1 (one unique remote URL); sum=%+v", sum.Internalized, sum)
	}
	out, rerr := io.ReadAll(outReader)
	if rerr != nil {
		t.Fatalf("read output: %v", rerr)
	}

	assertOneImageResolvedByEveryHTMLLeaf(t, out, 2)
}

// TestInternalize_SharedImageAcrossDisjointSubtrees is the
// non-streaming Internalize() counterpart to
// TestInternalizeReader_SharedImageAcrossDisjointSubtrees, run
// against the same MIME shape, so both entry points are pinned
// against the same set of shapes (issue #324).
func TestInternalize_SharedImageAcrossDisjointSubtrees(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes())
	}))
	defer srv.Close()

	cfg := testFetcherCfg(t, srv)
	imgURL := srv.URL + "/shared.png"
	raw := sharedImageDisjointSubtreesHTML(imgURL)

	out, sum, err := Internalize(context.Background(), raw, cfg, DKIMVerdict{})
	if err != nil {
		t.Fatalf("Internalize: %v", err)
	}
	if !sum.Modified {
		t.Fatalf("expected Modified=true; sum=%+v", sum)
	}
	if sum.Internalized != 1 {
		t.Fatalf("Internalized=%d, want 1; sum=%+v", sum.Internalized, sum)
	}

	parsed, perr := mailparse.Parse(bytes.NewReader(out), mailparse.NewParseOptions())
	if perr != nil {
		t.Fatalf("mailparse.Parse(rebuilt): %v", perr)
	}
	cids := collectContentIDsWithSuffix(parsed.Body, "@herold")
	if len(cids) != 1 {
		t.Fatalf("found %d parts with a freshly-minted Content-ID, want exactly 1; cids=%v", len(cids), cids)
	}
}

// silence unused imports when the test set narrows
var (
	_ = io.ReadAll
	_ = url.Parse
	_ = netip.Addr{}
)

// storedText returns the message bytes followed by every decoded text
// part, so that a URL or data URI is found whatever the transfer
// encoding.
func storedText(t *testing.T, raw []byte) string {
	t.Helper()
	msg, err := mailparse.Parse(bytes.NewReader(raw), mailparse.NewLenientParseOptions())
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var sb strings.Builder
	sb.Write(raw)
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
