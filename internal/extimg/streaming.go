package extimg

// InternalizeReader rewrites a message by splicing: the received bytes
// are kept, and only these ranges change (REQ-STORE-17/19):
//
//   - the top-level DKIM-Signature, Authentication-Results and
//     X-Herold-Body-Modified fields;
//   - the body, Content-Type and Content-Transfer-Encoding of each HTML
//     body part that references an external image;
//   - the fetched images, each added once (issue #324): inside the
//     multipart/related that is the lowest common ancestor of the parts
//     referencing it, else in a multipart/related wrapped around that
//     ancestor.
//
// HTML attachments and signed or encrypted subtrees are left alone. The
// result is parsed again and compared with the original; whenever the
// rewrite cannot be shown to keep the message whole, the original is
// returned unchanged.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/mailparse"
)

// htmlLeafRef is one text/html leaf found in the parsed Part tree, along
// with its path (the sequence of child indices from the message root).
type htmlLeafRef struct {
	Path []int
	Part mailparse.Part
}

// collectHTMLLeaves walks p depth-first, left-to-right, and returns every
// text/html body part with non-empty decoded Text, in document order.
// Attachments and signed or encrypted subtrees are not body parts.
func collectHTMLLeaves(p mailparse.Part, path []int) []htmlLeafRef {
	switch ct := strings.ToLower(p.ContentType); {
	case p.Disposition == mailparse.DispositionAttachment,
		ct == "multipart/signed", ct == "multipart/encrypted":
		return nil
	}
	if len(p.Children) == 0 {
		if strings.EqualFold(p.ContentType, "text/html") && p.Text != "" {
			return []htmlLeafRef{{Path: append([]int(nil), path...), Part: p}}
		}
		return nil
	}
	var out []htmlLeafRef
	for i, c := range p.Children {
		out = append(out, collectHTMLLeaves(c, appendPath(path, i))...)
	}
	return out
}

// appendPath returns a new path with i appended, never aliasing path's
// backing array (siblings in the same recursion frame must not share
// storage).
func appendPath(path []int, i int) []int {
	out := make([]int, len(path)+1)
	copy(out, path)
	out[len(path)] = i
	return out
}

// pathKey renders a tree path as a map key. Distinct paths (including the
// root, nil) always render distinctly.
func pathKey(path []int) string {
	return fmt.Sprint(path)
}

// lcaPath returns the lowest common ancestor path of leaves[idxs[i]] for
// every i -- the longest path prefix shared by all of them. Returns the
// root path (nil) for an empty idxs, a defensive fallback that should
// never be exercised: every successfully-fetched URL originates from
// extractCandidates on at least one leaf's own text, so its referencing
// set is never empty.
func lcaPath(leaves []htmlLeafRef, idxs []int) []int {
	if len(idxs) == 0 {
		return nil
	}
	lca := append([]int(nil), leaves[idxs[0]].Path...)
	for _, idx := range idxs[1:] {
		lca = commonPrefix(lca, leaves[idx].Path)
	}
	return lca
}

// commonPrefix returns the longest common prefix of a and b.
func commonPrefix(a, b []int) []int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	return append([]int(nil), a[:i]...)
}

// InternalizeReader rewrites the message referenced by src using the
// pre-parsed mailparse.Message for structure. Returns a streaming io.Reader
// of the rewritten message, the audit summary, and any fatal error.
func InternalizeReader(
	ctx context.Context,
	src io.ReaderAt,
	srcSize int64,
	msg mailparse.Message,
	cfg Config,
	verdict DKIMVerdict,
) (out io.Reader, sum AuditSummary, err error) {
	// A panic on a hostile message keeps the original.
	defer func() {
		if r := recover(); r != nil {
			out, err = io.NewSectionReader(src, 0, srcSize), nil
			sum = AuditSummary{Mode: cfg.Mode, OriginalSize: int(srcSize), RewrittenSize: int(srcSize),
				ParseError: fmt.Sprintf("not rewritten: panic: %v", r)}
		}
	}()
	cfg.resolveOptional()
	if err := cfg.validate(); err != nil {
		return io.NewSectionReader(src, 0, srcSize), AuditSummary{
			Mode: cfg.Mode, OriginalSize: int(srcSize),
			RewrittenSize: int(srcSize), NotEligibleReason: err.Error(),
		}, nil
	}
	start := time.Now()
	sum = AuditSummary{
		Mode:          cfg.Mode,
		OriginalSize:  int(srcSize),
		RewrittenSize: int(srcSize),
		FailureCounts: map[FetchOutcome]int{},
	}

	unchanged := func(reason string) (io.Reader, AuditSummary, error) {
		sum.NotEligibleReason = reason
		// Nothing of a declined rewrite is stored or retried.
		sum.Internalized, sum.Placeholdered = 0, 0
		sum.FailedURLs, sum.FailedImageTemplate = nil, nil
		sum.WallClock = time.Since(start)
		return io.NewSectionReader(src, 0, srcSize), sum, nil
	}

	if cfg.Mode == ModePassthrough {
		sum.NotEligibleReason = "mode=passthrough"
		sum.WallClock = time.Since(start)
		return io.NewSectionReader(src, 0, srcSize), sum, nil
	}

	leaves := collectHTMLLeaves(msg.Body, nil)
	if len(leaves) == 0 {
		sum.NotEligibleReason = "no_html_body"
		sum.WallClock = time.Since(start)
		return io.NewSectionReader(src, 0, srcSize), sum, nil
	}
	sum.HTMLPartsScanned = len(leaves)
	total := 0
	for _, lf := range leaves {
		total += len(lf.Part.Text)
		if lf.Part.TextTruncated || total > MaxRewriteHTMLBytes {
			return unchanged("not rewritten: HTML over the rewrite size limit")
		}
	}

	// Extract candidates per leaf (so each leaf's own references are
	// known for placement below) and fetch the message-wide deduplicated
	// union.
	leafCands := make([][]candidate, len(leaves))
	urlSeen := map[string]bool{}
	var allCands []candidate
	for i, lf := range leaves {
		cs, cerr := extractCandidates([]byte(lf.Part.Text))
		if cerr == nil && len(cs) > 0 {
			if why := unrewritable(lf.Part); why != "" {
				return unchanged("not rewritten: " + why)
			}
		}
		if cerr != nil {
			sum.ParseError = cerr.Error()
			sum.WallClock = time.Since(start)
			return io.NewSectionReader(src, 0, srcSize), sum, nil
		}
		leafCands[i] = cs
		for _, c := range cs {
			if !urlSeen[c.URL] {
				urlSeen[c.URL] = true
				allCands = append(allCands, c)
			}
		}
	}
	sum.Candidates = len(allCands)
	if len(allCands) == 0 {
		sum.NotEligibleReason = "no_external_refs"
		sum.WallClock = time.Since(start)
		return io.NewSectionReader(src, 0, srcSize), sum, nil
	}

	fetchCtx, cancel := context.WithTimeout(ctx, cfg.PerMessageTimeout)
	defer cancel()

	fetcher := NewFetcher(cfg)
	results := fetchAllBudgeted(fetchCtx, fetcher, cfg, allCands, &sum)

	cidMap := make(map[string]string, len(results))
	var inlines []inlinePart
	for _, r := range results {
		if r.Outcome != FetchOK {
			sum.Failed++
			sum.FailureCounts[r.Outcome]++
			continue
		}
		cid := newContentID()
		cidMap[r.URL] = cid
		inlines = append(inlines, inlinePart{cid: cid, ct: r.ContentType, body: r.Bytes})
		sum.Internalized++
	}
	if len(inlines) == 0 {
		sum.NotEligibleReason = "no_successful_fetches"
	}

	// Rewrite the HTML of each leaf that references an external image,
	// and collect failed-URL / placeholder bookkeeping.
	leafHTML := map[int][]byte{}
	var failedURLs []string
	failedSeen := map[string]bool{}
	var failedTemplate []byte
	for i, lf := range leaves {
		if len(leafCands[i]) == 0 {
			continue
		}
		rw, rerr := rewriteHTML([]byte(lf.Part.Text), cidMap)
		if rerr != nil {
			return unchanged("not rewritten: " + rerr.Error())
		}
		if sum.Failed > 0 {
			if fc, ferr := extractCandidates(rw); ferr == nil {
				for _, c := range fc {
					if !failedSeen[c.URL] {
						failedSeen[c.URL] = true
						failedURLs = append(failedURLs, c.URL)
					}
				}
				if len(fc) > 0 && failedTemplate == nil {
					// Best-effort representative template (issue #162
					// retry affordance): when multiple HTML leaves
					// still carry failed URLs, the first one found
					// stands in for the whole message, matching
					// RetryFailedImages' existing single-html-template
					// assumption (internal/extimg/retry.go splices
					// the template into one HTML leaf).
					failedTemplate = append([]byte(nil), rw...)
				}
			}
			if placeheld, perr := RewriteForPlaceholder(rw); perr == nil {
				rw = placeheld
			}
		}
		leafHTML[i] = rw
	}
	if sum.Failed > 0 {
		sum.FailedURLs = failedURLs
		sum.FailedImageTemplate = failedTemplate
		sum.Placeholdered = sum.Failed
	}

	// Group successfully-fetched images by the lowest common ancestor of
	// the HTML leaves that reference them (issue #324): each image is
	// placed -- and therefore emitted -- exactly once.
	referencing := map[string][]int{}
	for i, cs := range leafCands {
		for _, c := range cs {
			if cid, ok := cidMap[c.URL]; ok {
				referencing[cid] = append(referencing[cid], i)
			}
		}
	}
	groups := map[string][]inlinePart{}
	for _, in := range inlines {
		lca := lcaPath(leaves, referencing[in.cid])
		key := pathKey(lca)
		groups[key] = append(groups[key], in)
	}

	edits := map[string]leafEdit{}
	for i, html := range leafHTML {
		edits[pathKey(leaves[i].Path)] = leafEdit{part: leaves[i].Part, html: html}
	}
	rewritten, serr := splice(src, srcSize, msg, edits, groups, cfg, verdict)
	if serr != nil {
		return unchanged("not rewritten: " + serr.Error())
	}

	sum.Modified = true
	sum.RewrittenSize = 0 // caller updates from blob size after Blobs().Put
	sum.WallClock = time.Since(start)
	return bytes.NewReader(rewritten), sum, nil
}

// isMsgDroppedHeader returns true for top-level message headers that the
// rewrite replaces or omits.
func isMsgDroppedHeader(name string, cfg Config) bool {
	switch strings.ToLower(name) {
	case "authentication-results", "x-herold-body-modified":
		// Re-stamped by the rewrite.
		return true
	case "dkim-signature":
		return cfg.DKIM != DKIMKeep
	}
	return false
}

// appendInlineParts writes MIME parts for newly-fetched inline images into w.
func appendInlineParts(w *bytes.Buffer, inlines []inlinePart, boundary string) {
	for _, in := range inlines {
		fmt.Fprintf(w, "--%s\r\n", boundary)
		fmt.Fprintf(w, "Content-Type: %s\r\n", in.ct)
		w.WriteString("Content-Transfer-Encoding: base64\r\n")
		fmt.Fprintf(w, "Content-ID: <%s>\r\n", in.cid)
		w.WriteString("Content-Disposition: inline\r\n")
		w.WriteString("\r\n")
		enc := base64.StdEncoding.EncodeToString(in.body)
		for len(enc) > 76 {
			w.WriteString(enc[:76])
			w.WriteString("\r\n")
			enc = enc[76:]
		}
		if len(enc) > 0 {
			w.WriteString(enc)
			w.WriteString("\r\n")
		}
		w.WriteString("\r\n")
	}
}

// extractMIMEBoundary extracts the boundary parameter from a Content-Type value.
func extractMIMEBoundary(rawCT string) string {
	_, params, err := mime.ParseMediaType(rawCT)
	if err != nil {
		return ""
	}
	return params["boundary"]
}

// sMakeBoundary generates a unique MIME boundary for new multipart/related
// wrappers created around HTML + inline images.
func sMakeBoundary() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "herold_" + hex.EncodeToString(b[:])
}
