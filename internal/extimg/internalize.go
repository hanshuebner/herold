package extimg

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/hanshuebner/herold/internal/mailparse"
)

// REQ-EXTIMG-02 / REQ-EXTIMG-50..53: orchestrator. Takes wire bytes of
// an inbound message, parses it, fetches every external image, attaches
// the bytes as inline parts, rewrites the HTML to cid: refs, and
// returns a rebuilt message. Strips DKIM-Signature and inbound
// Authentication-Results when DKIM == strip (REQ-EXTIMG-41/-42), emits
// a server-stamped Authentication-Results recording the pre-rewrite
// verdict (REQ-EXTIMG-43), and adds X-Herold-Body-Modified
// (REQ-EXTIMG-44).
//
// On any unrecoverable error the orchestrator returns the original
// bytes unchanged with a Modified=false summary; the caller stores the
// message verbatim and delivery does not fail (REQ-EXTIMG-61).

// DKIMVerdict describes the result of DKIM verification on the wire-
// original body, captured by the caller before Internalize runs. It is
// rendered into the server-stamped Authentication-Results header
// (REQ-EXTIMG-40 / REQ-EXTIMG-43).
type DKIMVerdict struct {
	// Result is one of "pass", "fail", "none", "tempfail",
	// "permerror", "neutral", "policy". Empty means "no verification
	// happened" and produces a `dkim=none` line.
	Result string
	// SigningDomain is the d= value from the DKIM-Signature when the
	// verification succeeded; empty otherwise.
	SigningDomain string
	// Selector is the s= value from the DKIM-Signature.
	Selector string
}

// AuditSummary is the per-message rewrite outcome (REQ-EXTIMG-62).
// Returned alongside the rewritten bytes so the ingest path can stash
// it in the message's audit field.
type AuditSummary struct {
	Mode              Mode
	Modified          bool
	HTMLPartsScanned  int
	Candidates        int
	Internalized      int
	Failed            int
	FailureCounts     map[FetchOutcome]int
	OriginalSize      int
	RewrittenSize     int
	WallClock         time.Duration
	ParseError        string // non-empty when parse failed
	NotEligibleReason string // non-empty when message was eligible-but-skipped
	TruncatedAtImage  int    // REQ-EXTIMG-22; 0 = not truncated
	// Placeholdered is the count of candidate URLs that survived the
	// fetch pass (typically because the origin returned an error or the
	// fetcher rejected the response) and were rewritten to the inline
	// placeholder data URI before the message body was rebuilt. Distinct
	// from Failed: Failed counts attempted-but-failed fetches; this
	// counts how many of those URLs were replaced in the stored body.
	// Equals Failed in the success path; 0 when the placeholder pass is
	// skipped (parse failure, no candidates, passthrough mode).
	Placeholdered int

	// FailedURLs is the deduplicated, document-order list of external
	// URLs that failed to internalize and were placeholdered. Empty
	// unless Failed > 0. Callers that want a user-triggered retry
	// affordance (issue #162) persist this server-side, keyed to the
	// message; it is never present in the rewritten body returned
	// alongside this summary and MUST NOT be serialised into any
	// client-facing response or bare log line (log only len(FailedURLs)).
	FailedURLs []string

	// FailedImageTemplate is the rewritten HTML captured immediately
	// before the placeholder pass: already-successful images carry
	// cid: references, still-failing ones retain their original
	// http(s) URL. Nil unless Failed > 0. Same server-only handling
	// rules as FailedURLs -- RetryFailedImages consumes this to splice
	// freshly-fetched images back into their original document
	// position without ever re-deriving a URL from the delivered
	// (placeholder-only) body.
	FailedImageTemplate []byte
}

// Internalize is the top-level entry. raw is the wire bytes accepted
// off the SMTP transport. cfg is the operator config; verdict is the
// DKIM result captured before rewriting (may be zero-value when DKIM
// is not in scope for this message).
//
// Returns (rewrittenBytes, summary, nil) on success; the rewrittenBytes
// MAY equal raw when there were no candidates or when mode is
// passthrough. Errors are reserved for catastrophes the caller cannot
// reasonably fall back from (e.g. ctx cancellation propagated mid-
// fetch); routine fetch failures are recorded in summary, not returned.
func Internalize(
	ctx context.Context,
	raw []byte,
	cfg Config,
	verdict DKIMVerdict,
) (result []byte, audit AuditSummary, err error) {
	// A panic on a hostile message keeps the original.
	defer func() {
		if r := recover(); r != nil {
			result, err = raw, nil
			audit = AuditSummary{Mode: cfg.Mode, OriginalSize: len(raw), RewrittenSize: len(raw),
				ParseError: fmt.Sprintf("not rewritten: panic: %v", r)}
		}
	}()
	cfg.resolveOptional()
	if err := cfg.validate(); err != nil {
		return raw, AuditSummary{Mode: cfg.Mode, OriginalSize: len(raw),
			RewrittenSize: len(raw), NotEligibleReason: err.Error()}, nil
	}
	start := time.Now()
	sum := AuditSummary{
		Mode:          cfg.Mode,
		OriginalSize:  len(raw),
		RewrittenSize: len(raw),
		FailureCounts: map[FetchOutcome]int{},
	}

	if cfg.Mode == ModePassthrough {
		sum.NotEligibleReason = "mode=passthrough"
		sum.WallClock = time.Since(start)
		return raw, sum, nil
	}

	src := bytes.NewReader(raw)
	msg, err := ParseForRewrite(src, int64(len(raw)))
	if err != nil {
		sum.ParseError = err.Error()
		sum.WallClock = time.Since(start)
		return raw, sum, nil
	}
	r, sum, err := InternalizeReader(ctx, src, int64(len(raw)), msg, cfg, verdict)
	if err != nil || !sum.Modified {
		return raw, sum, err
	}
	out, err := io.ReadAll(r)
	if err != nil {
		sum.Modified = false
		sum.ParseError = err.Error()
		return raw, sum, nil
	}
	sum.RewrittenSize = len(out)
	sum.WallClock = time.Since(start)
	return out, sum, nil
}

// MaxRewriteHTMLBytes is the most decoded HTML, over all body parts of a
// message, that is rewritten. The HTML document tree takes many times
// the size of its source, so this bounds the memory of a rewrite; a
// larger message is stored as received and keeps its remote image
// references, which the display rules for external images handle.
const MaxRewriteHTMLBytes = 2 << 20

// ParseForRewrite parses a message that is about to be re-serialized;
// size is its length in bytes, which the caller has already limited.
// Bodies are decoded by mailparse, the decoder that serves JMAP, so the
// stored text reads back as it did before the rewrite. Malformed
// transfer encodings are an error, which leaves the message verbatim
// (REQ-EXTIMG-13 / REQ-EXTIMG-61).
func ParseForRewrite(src io.Reader, size int64) (mailparse.Message, error) {
	opts := mailparse.NewParseOptions()
	opts.StrictCharset = false
	opts.MaxSize = size
	// A rewritten part is re-encoded from its decoded text, so the text
	// must be complete; a longer one is marked truncated.
	opts.MaxTextPartBytes = MaxRewriteHTMLBytes
	return mailparse.Parse(src, opts)
}

// inlinePart is the per-image bundle the rewrite inserts as an inline
// MIME part.
type inlinePart struct {
	cid  string
	ct   string
	body []byte
}

// fetchAllBudgeted runs the candidate fetches in parallel up to
// cfg.ConcurrentFetches, enforcing the per-message image count
// (REQ-EXTIMG-22) and cumulative byte (REQ-EXTIMG-23) caps.
func fetchAllBudgeted(
	ctx context.Context,
	fetcher *Fetcher,
	cfg Config,
	cands []candidate,
	sum *AuditSummary,
) []FetchResult {
	if len(cands) > cfg.MaxPerMessageImages && cfg.MaxPerMessageImages > 0 {
		sum.TruncatedAtImage = cfg.MaxPerMessageImages
		cands = cands[:cfg.MaxPerMessageImages]
	}
	out := make([]FetchResult, len(cands))
	sem := make(chan struct{}, cfg.ConcurrentFetches)
	var (
		wg         sync.WaitGroup
		mu         sync.Mutex
		usedBytes  int64
		messageCap = cfg.MaxPerMessageBytes
	)
	for i, c := range cands {
		i, c := i, c
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			r := fetchRecovered(ctx, fetcher, c.URL)
			mu.Lock()
			defer mu.Unlock()
			// Per-message cumulative cap: if accepting this would
			// exceed messageCap, mark it as message_budget instead.
			if r.Outcome == FetchOK && messageCap > 0 &&
				usedBytes+int64(len(r.Bytes)) > messageCap {
				r.Outcome = FetchMessageBudget
				r.Reason = fmt.Sprintf("would exceed per-message cap %d", messageCap)
				r.Bytes = nil
			} else if r.Outcome == FetchOK {
				usedBytes += int64(len(r.Bytes))
			}
			out[i] = r
		}()
	}
	wg.Wait()
	return out
}

// fetchRecovered turns a panic inside a fetch into a failed fetch; it
// runs on its own goroutine, which the caller's recover does not cover.
func fetchRecovered(ctx context.Context, f *Fetcher, url string) (r FetchResult) {
	defer func() {
		if p := recover(); p != nil {
			r = FetchResult{URL: url, Outcome: FetchTransport, Reason: fmt.Sprintf("panic: %v", p)}
		}
	}()
	return f.Fetch(ctx, url)
}

// newContentID returns a Message-ID-shaped opaque id without angle
// brackets. The "@herold" suffix matches the host stamp and helps
// debuggers spot rewriter-generated parts.
func newContentID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:]) + "@herold"
}

// buildAuthResults renders the server-stamped Authentication-Results
// value (REQ-EXTIMG-43). When verdict.Result is empty we emit
// "dkim=none". Format follows RFC 8601's authres-result production.
func buildAuthResults(host string, v DKIMVerdict) string {
	res := strings.ToLower(strings.TrimSpace(v.Result))
	if res == "" {
		res = "none"
	}
	var b strings.Builder
	b.WriteString(host)
	b.WriteString("; dkim=")
	b.WriteString(res)
	if v.SigningDomain != "" {
		b.WriteString(" header.d=")
		b.WriteString(v.SigningDomain)
	}
	if v.Selector != "" {
		b.WriteString(" header.s=")
		b.WriteString(v.Selector)
	}
	b.WriteString(" (verified at delivery; body modified for image-privacy rewrite)")
	return b.String()
}
