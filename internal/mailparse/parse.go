package mailparse

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"

	"golang.org/x/text/transform"
)

// DefaultMaxSize caps a parsed message at 50 MiB unless the caller overrides it.
const DefaultMaxSize int64 = 50 * 1024 * 1024

// DefaultMaxDepth caps the nesting of multipart trees the parser will walk.
const DefaultMaxDepth = 32

// DefaultMaxParts caps the total number of MIME parts (branches + leaves) accepted.
const DefaultMaxParts = 10000

// DefaultMaxHeaderLine is the upper bound on the length of any header line in bytes.
// RFC 5322 §2.1.1 requires 998 chars; we allow a small tolerance for accidental trailing CR.
const DefaultMaxHeaderLine = 998

// DefaultMaxTextPartBytes caps how many decoded bytes are stored in Part.Text.
// Parts larger than this are truncated and Part.TextTruncated is set to true.
// The decoded size is always stored accurately in Part.Size.
const DefaultMaxTextPartBytes = 1 << 20 // 1 MiB

// ParseOptions controls the strictness caps applied by Parse. The zero value is
// not recommended; use NewParseOptions for defaults.
type ParseOptions struct {
	MaxSize       int64
	MaxDepth      int
	MaxParts      int
	MaxHeaderLine int
	// MaxTextPartBytes caps the number of decoded bytes stored in Part.Text.
	// Parts larger than this are truncated and Part.TextTruncated is set.
	// The full decoded size is always recorded in Part.Size.
	// Defaults to DefaultMaxTextPartBytes when zero.
	MaxTextPartBytes int64
	StrictCharset    bool
	StrictBase64     bool
	StrictQP         bool
	// StrictHeaderLine, when true, rejects any header line longer than MaxHeaderLine.
	StrictHeaderLine bool
	// StrictBoundary, when true, rejects messages that end without a closing boundary marker.
	StrictBoundary bool
}

// NewParseOptions returns the recommended defaults for production use.
func NewParseOptions() ParseOptions {
	return ParseOptions{
		MaxSize:          DefaultMaxSize,
		MaxDepth:         DefaultMaxDepth,
		MaxParts:         DefaultMaxParts,
		MaxHeaderLine:    DefaultMaxHeaderLine,
		MaxTextPartBytes: DefaultMaxTextPartBytes,
		StrictCharset:    true,
		StrictBase64:     true,
		StrictQP:         true,
		StrictHeaderLine: false,
		StrictBoundary:   true,
	}
}

// NewLenientParseOptions returns the parser options for a path that renders
// or indexes a message that was already accepted and stored: MaxSize,
// MaxDepth, MaxParts, MaxHeaderLine and MaxTextPartBytes stay at the
// NewParseOptions defaults (resource caps still apply), but every
// StrictXxx cap that can discard the WHOLE message over a single
// malformed leaf -- a missing closing "--boundary--" marker, a declared
// charset that does not decode cleanly, malformed base64, or malformed
// quoted-printable -- is relaxed so the leaf degrades to a best-effort
// recovery (recorded in that Part's DecodeErrors) instead of the entire
// message failing to parse.
//
// A message already accepted and stored must render whatever can be
// recovered from it; rejecting it again at render time turns a lenient
// acceptance into permanent invisibility (re #285). This matches the
// all-relaxed policy internal/storefts already used for FTS indexing
// (see its own doc comment) and internal/webpush /
// internal/protojmap/mail/searchsnippet already used for preview text;
// it is broader than the two-flag (StrictBoundary/StrictCharset)
// leniency #279 gave internal/imapimport's ingest path specifically,
// which this constructor does not change. Callers that decide whether
// to ACCEPT a not-yet-stored message (SMTP inbound DATA, outbound
// submission validation) are a different question and must keep using
// NewParseOptions.
func NewLenientParseOptions() ParseOptions {
	opts := NewParseOptions()
	opts.StrictBoundary = false
	opts.StrictCharset = false
	opts.StrictBase64 = false
	opts.StrictQP = false
	return opts
}

// applyDefaults fills zero fields with production defaults so callers may pass a sparse struct.
func (o *ParseOptions) applyDefaults() {
	if o.MaxSize <= 0 {
		o.MaxSize = DefaultMaxSize
	}
	if o.MaxDepth <= 0 {
		o.MaxDepth = DefaultMaxDepth
	}
	if o.MaxParts <= 0 {
		o.MaxParts = DefaultMaxParts
	}
	if o.MaxHeaderLine <= 0 {
		o.MaxHeaderLine = DefaultMaxHeaderLine
	}
	if o.MaxTextPartBytes <= 0 {
		o.MaxTextPartBytes = DefaultMaxTextPartBytes
	}
}

// Parse consumes an RFC 5322 message from r and returns the decoded Message.
// Parse is pure CPU work; it does not take a context.
//
// The raw message is buffered in RAM (bounded by MaxSize) in order to walk the
// MIME tree and record raw part offsets. Non-text part bodies are NOT decoded
// into RAM; only their raw byte offset and decoded size are stored. Text parts
// are decoded into Part.Text up to MaxTextPartBytes. Call Part.OpenBody to
// stream any part's decoded content on demand.
func Parse(r io.Reader, opts ParseOptions) (Message, error) {
	opts.applyDefaults()

	raw, tooLarge, err := readCapped(r, opts.MaxSize)
	if err != nil {
		return Message{}, err
	}
	if tooLarge {
		tooLargeErr := &ParseError{
			Reason:    ReasonTooLarge,
			Message:   fmt.Sprintf("input exceeds MaxSize=%d bytes", opts.MaxSize),
			PartIndex: -1,
		}
		// raw holds MaxSize+1 bytes -- far more than any realistic header
		// block -- so the headers (and the Envelope built from them) can
		// still be recovered even though the body is too large to walk.
		// Callers that only check for a nil error today already discard
		// this Message; callers that inspect it via errors.Is(err,
		// ErrTooLarge) get a non-empty From/Subject/MessageID instead of
		// a fully zero-valued Message (re #244).
		if msg, herr := parseHeadersOnly(raw); herr == nil {
			return msg, tooLargeErr
		}
		return Message{}, tooLargeErr
	}

	if bad := findOverlongHeaderLine(raw, opts.MaxHeaderLine); bad > 0 {
		if opts.StrictHeaderLine {
			return Message{}, &ParseError{
				Reason:     ReasonMalformed,
				Message:    "header line exceeds maximum length",
				PartIndex:  -1,
				HeaderLine: bad,
			}
		}
	}

	w := &mimeWalker{
		raw:  raw,
		opts: &opts,
	}
	return w.parseMessage()
}

// mimeWalker drives the recursive MIME parse over the raw bytes.
type mimeWalker struct {
	raw       []byte
	opts      *ParseOptions
	partCount int // total parts allocated so far
	// internalized is set while walking a message that carries the
	// image-internalization marker (see mislabelledRewrite).
	internalized bool
}

func (w *mimeWalker) nextPartIdx() (int, error) {
	idx := w.partCount
	w.partCount++
	if w.partCount > w.opts.MaxParts {
		return idx, &ParseError{
			Reason:    ReasonTooManyParts,
			Message:   fmt.Sprintf("part count exceeded MaxParts=%d", w.opts.MaxParts),
			PartIndex: idx,
		}
	}
	return idx, nil
}

func (w *mimeWalker) parseMessage() (Message, error) {
	// net/mail.ReadMessage parses top-level RFC 5322 headers. It is very
	// tolerant of malformed headers and missing MIME-Version.
	nmsg, err := mail.ReadMessage(bytes.NewReader(w.raw))
	if err != nil {
		return Message{}, &ParseError{
			Reason:    ReasonMalformed,
			Message:   "net/mail: " + err.Error(),
			PartIndex: -1,
		}
	}

	hdrs := mimeHeaderToHeaders(textproto.MIMEHeader(nmsg.Header))

	w.internalized = hasInternalizedMarker(hdrs)

	// Locate the body start offset within w.raw.
	bodyStart := findBodyStart(w.raw)

	wd := newHeaderWordDecoder()
	rawSubject := hdrs.Get("Subject")
	subject := decodeHeaderOrRaw(wd, rawSubject)

	// Collect Authentication-Results values.
	arVals := hdrs.GetAll("Authentication-Results")
	authResultsRaw := strings.Join(arVals, ", ")

	msg := Message{
		Headers:        hdrs,
		Size:           int64(len(w.raw)),
		AuthResultsRaw: authResultsRaw,
	}

	// Parse top-level Content-Type.
	ct, ctParams, ctErr := parseContentType(hdrs.Get("Content-Type"))
	if ctErr != nil || ct == "" {
		ct, ctParams = fallbackContentType(hdrs.Get("Content-Transfer-Encoding"))
	}

	bodyLen := int64(len(w.raw)) - bodyStart
	if bodyLen < 0 {
		bodyLen = 0
	}

	body, perr := w.walkPart(hdrs, ct, ctParams, bodyStart, bodyLen, 0, 0, bodyStart)
	if perr != nil {
		return Message{}, perr
	}
	msg.Body = body
	msg.Envelope = buildEnvelopeFromHeaders(hdrs, subject, wd)

	return msg, nil
}

// parseEnclosedMessage parses the body of a message/rfc822 (or
// message/global) leaf -- located at the absolute byte range
// [rawOff, rawOff+rawLen) within w.raw -- as a standalone RFC 5322
// message. It mirrors parseMessage, but the part offsets it produces
// stay absolute into w.raw (rather than relative to a copied sub-slice)
// so Part.OpenBody/RawBody on the enclosed message's own parts resolve
// against the same io.ReaderAt the outer message's parts use.
//
// depth is the recursion-depth budget already spent reaching this leaf
// (ordinary multipart nesting plus any message/rfc822 levels already
// unwrapped): walkPart passes its own depth+1, so repeated enclosure
// shares DefaultMaxDepth with ordinary multipart nesting instead of
// resetting to zero at every message/rfc822 boundary, which would
// otherwise let a crafted chain of nested bounces escape the cap
// entirely. Exceeding the cap is not fatal to the OUTER parse: the
// caller (walkPart) records the returned error in the leaf's
// DecodeErrors and leaves Part.Enclosed nil, matching every other
// best-effort leaf-decode failure in this package.
func (w *mimeWalker) parseEnclosedMessage(rawOff, rawLen int64, depth int) (Message, error) {
	if depth > w.opts.MaxDepth {
		return Message{}, &ParseError{
			Reason:    ReasonDepthExceeded,
			Message:   fmt.Sprintf("enclosed message nesting exceeded MaxDepth=%d", w.opts.MaxDepth),
			PartIndex: w.partCount,
		}
	}
	if rawOff < 0 || rawLen < 0 || rawOff+rawLen > int64(len(w.raw)) {
		return Message{}, &ParseError{
			Reason:    ReasonMalformed,
			Message:   "enclosed message: body range out of bounds",
			PartIndex: -1,
		}
	}
	raw := w.raw[rawOff : rawOff+rawLen]
	nmsg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return Message{}, &ParseError{
			Reason:    ReasonMalformed,
			Message:   "net/mail: " + err.Error(),
			PartIndex: -1,
		}
	}
	hdrs := mimeHeaderToHeaders(textproto.MIMEHeader(nmsg.Header))
	bodyStartRel := findBodyStart(raw)
	bodyStartAbs := rawOff + bodyStartRel

	wd := newHeaderWordDecoder()
	subject := decodeHeaderOrRaw(wd, hdrs.Get("Subject"))
	arVals := hdrs.GetAll("Authentication-Results")
	authResultsRaw := strings.Join(arVals, ", ")

	msg := Message{
		Headers:        hdrs,
		Size:           rawLen,
		AuthResultsRaw: authResultsRaw,
	}

	ct, ctParams, ctErr := parseContentType(hdrs.Get("Content-Type"))
	if ctErr != nil || ct == "" {
		ct, ctParams = fallbackContentType(hdrs.Get("Content-Transfer-Encoding"))
	}

	bodyLen := rawLen - bodyStartRel
	if bodyLen < 0 {
		bodyLen = 0
	}

	// The marker describes the message whose headers carry it.
	outer := w.internalized
	w.internalized = hasInternalizedMarker(hdrs)
	body, perr := w.walkPart(hdrs, ct, ctParams, bodyStartAbs, bodyLen, depth, rawOff, bodyStartAbs)
	w.internalized = outer
	if perr != nil {
		return Message{}, perr
	}
	msg.Body = body
	msg.Envelope = buildEnvelopeFromHeaders(hdrs, subject, wd)

	return msg, nil
}

// walkPart processes a single MIME part (either the message root or a part
// within a multipart container). rawBodyOff and rawBodyLen describe the raw
// (CTE-encoded) body bytes within w.raw. rawHdrOff and rawHdrEnd describe the
// part's own raw MIME header block within w.raw (rawHdrEnd is the offset of
// the first body byte, i.e. the header block includes the blank-line
// separator). depth is the recursion depth for cap enforcement.
func (w *mimeWalker) walkPart(hdrs Headers, ct string, ctParams map[string]string, rawBodyOff, rawBodyLen int64, depth int, rawHdrOff, rawHdrEnd int64) (Part, error) {
	if depth > w.opts.MaxDepth {
		return Part{}, &ParseError{
			Reason:    ReasonDepthExceeded,
			Message:   fmt.Sprintf("nesting depth exceeded MaxDepth=%d", w.opts.MaxDepth),
			PartIndex: w.partCount,
		}
	}
	idx, err := w.nextPartIdx()
	if err != nil {
		return Part{}, err
	}

	ctLower := strings.ToLower(ct)
	charset := strings.TrimSpace(ctParams["charset"])
	cteHeader := strings.TrimSpace(hdrs.Get("Content-Transfer-Encoding"))
	cteLower := strings.ToLower(cteHeader)
	// RFC 3676: the "format" and "delsp" Content-Type parameters flag
	// text/plain bodies that need reception-side reflow (re #261).
	format := strings.ToLower(strings.TrimSpace(ctParams["format"]))
	delSp := strings.EqualFold(strings.TrimSpace(ctParams["delsp"]), "yes")

	dispHeader := hdrs.Get("Content-Disposition")
	dispType, dispParams, _ := parseContentType(dispHeader)

	p := Part{
		ContentType:             ct,
		Charset:                 charset,
		ContentTransferEncoding: cteHeader,
		Headers:                 hdrs,
		Disposition:             parseDisposition(dispType),
		Filename:                extractFilename(ctParams, dispParams),
		Format:                  format,
		DelSp:                   delSp,
		rawOffset:               rawBodyOff,
		rawLen:                  rawBodyLen,
		rawHeaderOffset:         rawHdrOff,
		rawHeaderLen:            rawHdrEnd - rawHdrOff,
		spanStart:               rawHdrOff,
		spanBody:                rawBodyOff,
		spanEnd:                 rawBodyOff + rawBodyLen,
	}

	// Multipart containers: recurse into children.
	if strings.HasPrefix(ctLower, "multipart/") {
		boundary := ctParams["boundary"]
		if boundary == "" {
			// No boundary parameter: treat as an opaque leaf.  Guard against a
			// negative rawBodyLen produced by malformed scanner output.
			if rawBodyLen < 0 || rawBodyOff < 0 || rawBodyOff+rawBodyLen > int64(len(w.raw)) {
				p.rawOffset = 0
				p.rawLen = 0
				p.Size = 0
				return p, nil
			}
			// The part may still carry a Content-Transfer-Encoding, so compute
			// the decoded size via the same streaming decoder as OpenBody.
			// Using rawBodyLen directly (the raw byte count) would diverge from
			// what OpenBody yields when a CTE is present, triggering the
			// checkOpenBody invariant (crasher corpus 17c18b4c3ad44374).
			rawBody := w.raw[rawBodyOff : rawBodyOff+rawBodyLen]
			size, decErrs, perr := w.countDecodedSize(rawBody, cteLower, idx)
			if perr != nil {
				return Part{}, perr
			}
			p.Size = size
			p.DecodeErrors = decErrs
			return p, nil
		}
		// Bounds check.
		if rawBodyOff < 0 || rawBodyLen < 0 || rawBodyOff+rawBodyLen > int64(len(w.raw)) {
			// Safety: treat as opaque leaf with no accessible body.
			p.rawOffset = 0
			p.rawLen = 0
			p.Size = 0
			return p, nil
		}
		bodySlice := w.raw[rawBodyOff : rawBodyOff+rawBodyLen]
		children, truncated, walkErr := w.walkMultipart(bodySlice, rawBodyOff, boundary, depth)
		if walkErr != nil {
			return Part{}, walkErr
		}
		if truncated && w.opts.StrictBoundary {
			return Part{}, &ParseError{
				Reason:    ReasonTruncated,
				Message:   fmt.Sprintf("multipart boundary %q has no closing marker", boundary),
				PartIndex: idx,
			}
		}
		p.Children = children
		// Containers have no direct raw body for OpenBody.
		p.rawOffset = 0
		p.rawLen = 0
		return p, nil
	}

	// Leaf part: decode for text parts, count size for non-text.
	if rawBodyOff < 0 || rawBodyLen < 0 || rawBodyOff+rawBodyLen > int64(len(w.raw)) {
		// Safety bounds failure: clear raw offsets so OpenBody cannot read
		// bytes that were not accounted for in p.Size.
		p.rawOffset = 0
		p.rawLen = 0
		return p, nil
	}
	rawBody := w.raw[rawBodyOff : rawBodyOff+rawBodyLen]

	if w.internalized && ctLower == "text/html" && mislabelledRewrite(rawBody, cteLower, charset) {
		charset = "utf-8"
		p.Charset = charset
	}

	switch {
	case strings.HasPrefix(ctLower, "text/") || ctLower == "message/delivery-status":
		// message/delivery-status (RFC 3464) is a sequence of
		// header-like field blocks, not a declared text/* media type,
		// but it is textual content a caller needs to read (re #513:
		// the classifier's Action/Status/Remote-MTA extraction) --
		// decoded exactly like a text/plain leaf. decodeTextPart's
		// text/html-specific charset reconciliation never triggers
		// here since ctLower != "text/html".
		text, size, truncated, decErrs, parseErr := w.decodeTextPart(rawBody, cteLower, charset, ctLower, idx)
		if parseErr != nil {
			return Part{}, parseErr
		}
		p.Text = text
		p.TextTruncated = truncated
		p.Size = size
		p.DecodeErrors = decErrs
	case ctLower == "message/rfc822" || ctLower == "message/global":
		// The enclosed original inside a delivery-status report
		// (RFC 3464) is the motivating case (re #513): recurse into
		// the leaf's own body as a standalone message so its
		// From/To/Subject/Date and text are available to callers.
		// depth+1 shares the ordinary multipart-nesting depth budget
		// so repeated message/rfc822 enclosure cannot escape
		// DefaultMaxDepth by resetting the counter at each boundary.
		if enclosed, encErr := w.parseEnclosedMessage(rawBodyOff, rawBodyLen, depth+1); encErr == nil {
			encl := enclosed
			p.Enclosed = &encl
		} else {
			p.DecodeErrors = append(p.DecodeErrors, "enclosed message: "+encErr.Error())
		}
		size, decErrs, parseErr := w.countDecodedSize(rawBody, cteLower, idx)
		if parseErr != nil {
			return Part{}, parseErr
		}
		p.Size = size
		p.DecodeErrors = append(p.DecodeErrors, decErrs...)
	default:
		size, decErrs, parseErr := w.countDecodedSize(rawBody, cteLower, idx)
		if parseErr != nil {
			return Part{}, parseErr
		}
		p.Size = size
		p.DecodeErrors = decErrs
	}

	return p, nil
}

// walkMultipart walks the raw body of a multipart/* part using a custom boundary
// scanner to track exact byte offsets. bodySlice is the raw bytes of the
// multipart body (after the container's headers). bodyBaseOff is the absolute
// offset of bodySlice[0] within w.raw. Returns child parts, a truncation flag,
// and any fatal error.
func (w *mimeWalker) walkMultipart(bodySlice []byte, bodyBaseOff int64, boundary string, depth int) ([]Part, bool, error) {
	// Use our own boundary scanner instead of mime/multipart so we have exact
	// byte offsets for each part's body. mime/multipart strips the pre-boundary
	// CRLF from part bodies, making offset tracking via substring search
	// unreliable when parts share content.
	parts, hasClose := scanMultipartBoundaries(bodySlice, boundary)

	var children []Part
	for _, sp := range parts {
		// Parse the part headers using net/mail's textproto reader.
		partHdrs, hdrErr := parsePartHeaders(bodySlice[sp.hdrStart:sp.hdrEnd])
		if hdrErr != nil {
			// Malformed part headers: skip this part but continue.
			continue
		}

		partCT, partCTParams, partCTErr := parseContentType(partHdrs.Get("Content-Type"))
		if partCTErr != nil || partCT == "" {
			partCT, partCTParams = fallbackContentType(partHdrs.Get("Content-Transfer-Encoding"))
		}

		absBodyOff := bodyBaseOff + sp.bodyStart
		bodyLen := sp.bodyEnd - sp.bodyStart
		absHdrOff := bodyBaseOff + sp.hdrStart
		absHdrEnd := bodyBaseOff + sp.bodyStart

		child, perr := w.walkPart(partHdrs, partCT, partCTParams, absBodyOff, bodyLen, depth+1, absHdrOff, absHdrEnd)
		if perr != nil {
			return nil, false, perr
		}
		children = append(children, child)
	}

	return children, !hasClose, nil
}

// scannedPart holds the byte ranges of one MIME part within a multipart body.
type scannedPart struct {
	hdrStart  int64 // offset of first header byte within bodySlice
	hdrEnd    int64 // offset of blank line terminator end within bodySlice
	bodyStart int64 // offset of first body byte (after header blank line)
	bodyEnd   int64 // offset of last body byte + 1 (before trailing CRLF before boundary)
}

// scanMultipartBoundaries splits bodySlice into MIME parts using the given boundary
// string. It returns the list of parts found and whether the close boundary
// (--boundary--) was present.
//
// Per RFC 2046 §5.1.1, each part is delimited by --boundary lines.
// The boundary line may optionally have a trailing LWSP before the CRLF.
// This scanner tolerates both CRLF and LF line endings.
func scanMultipartBoundaries(bodySlice []byte, boundary string) ([]scannedPart, bool) {
	delimiter := []byte("--" + boundary)
	var parts []scannedPart
	hasClose := false

	// Find all delimiter positions. A delimiter must appear at the start of a
	// line (i.e., preceded by \n or at position 0) and be followed by optional
	// LWSP and then CRLF or LF.
	pos := 0
	for pos < len(bodySlice) {
		// Find next occurrence of delimiter.
		idx := bytes.Index(bodySlice[pos:], delimiter)
		if idx < 0 {
			break
		}
		delimStart := pos + idx

		// Verify it's at the start of a line.
		if delimStart > 0 && bodySlice[delimStart-1] != '\n' {
			pos = delimStart + 1
			continue
		}

		// Find end of delimiter line.
		lineEnd := delimStart + len(delimiter)
		// Skip optional LWSP.
		for lineEnd < len(bodySlice) && (bodySlice[lineEnd] == ' ' || bodySlice[lineEnd] == '\t') {
			lineEnd++
		}
		// Check for close marker (--boundary--).
		isClose := false
		if lineEnd+2 <= len(bodySlice) && bodySlice[lineEnd] == '-' && bodySlice[lineEnd+1] == '-' {
			isClose = true
			lineEnd += 2
			// Skip optional LWSP after --.
			for lineEnd < len(bodySlice) && (bodySlice[lineEnd] == ' ' || bodySlice[lineEnd] == '\t') {
				lineEnd++
			}
		}
		// Skip CRLF or LF at end of delimiter line.
		if lineEnd < len(bodySlice) && bodySlice[lineEnd] == '\r' {
			lineEnd++
		}
		if lineEnd < len(bodySlice) && bodySlice[lineEnd] == '\n' {
			lineEnd++
		}

		if isClose {
			hasClose = true
			break
		}

		// This is a part-start delimiter. Part headers start at lineEnd.
		hdrStart := int64(lineEnd)

		// Find the end of the part headers (blank line: CRLFCRLF or LFLF).
		hdrEnd, bodyStart := findHdrEnd(bodySlice, lineEnd)
		if hdrEnd < 0 {
			// No header separator found; treat the rest as one big body.
			hdrEnd = len(bodySlice)
			bodyStart = hdrEnd
		}

		// Find start of next delimiter line (which ends this part's body).
		nextDelimPos := findNextBoundaryLine(bodySlice, bodyStart, delimiter)
		var bodyEnd int64
		if nextDelimPos < 0 {
			// No next boundary: body runs to end of bodySlice.
			bodyEnd = int64(len(bodySlice))
		} else {
			bodyEnd = int64(nextDelimPos)
			// Strip the trailing CRLF or LF that precedes the boundary.
			if bodyEnd > 0 && bodySlice[bodyEnd-1] == '\n' {
				bodyEnd--
			}
			if bodyEnd > 0 && bodySlice[bodyEnd-1] == '\r' {
				bodyEnd--
			}
		}

		parts = append(parts, scannedPart{
			hdrStart:  hdrStart,
			hdrEnd:    int64(hdrEnd),
			bodyStart: int64(bodyStart),
			bodyEnd:   bodyEnd,
		})

		// Advance scan position to just before the next delimiter.
		if nextDelimPos >= 0 {
			pos = nextDelimPos
		} else {
			break
		}
	}

	return parts, hasClose
}

// findHdrEnd finds the first empty line at or after startOff, which
// separates part headers from the body. Line ends may be CRLF or LF, in
// any mixture. It returns the offset just past the last header line's
// content and the offset of the first body byte, or (-1, -1) when there
// is no empty line. A part that starts with an empty line has no headers.
func findHdrEnd(b []byte, startOff int) (hdrEnd, bodyStart int) {
	prevEnd := startOff
	for pos := startOff; pos < len(b); {
		nl := bytes.IndexByte(b[pos:], '\n')
		if nl < 0 {
			break
		}
		next := pos + nl + 1
		line := b[pos : next-1]
		if len(line) == 0 || (len(line) == 1 && line[0] == '\r') {
			return prevEnd, next
		}
		prevEnd = pos + len(bytes.TrimSuffix(line, []byte("\r")))
		pos = next
	}
	return -1, -1
}

// findNextBoundaryLine finds the byte offset (within b) of the next delimiter
// line (--boundary) that starts at the beginning of a line, at or after fromOff.
// Returns -1 if not found.
func findNextBoundaryLine(b []byte, fromOff int, delimiter []byte) int {
	pos := fromOff
	for pos < len(b) {
		idx := bytes.Index(b[pos:], delimiter)
		if idx < 0 {
			return -1
		}
		delimPos := pos + idx
		// Must be at line start: preceded by \n or at pos 0.
		if delimPos == 0 || b[delimPos-1] == '\n' {
			return delimPos
		}
		pos = delimPos + 1
	}
	return -1
}

// parsePartHeaders parses the raw header bytes of a MIME part.
// hdrBytes should NOT include the trailing blank line; it's the raw header block.
func parsePartHeaders(hdrBytes []byte) (Headers, error) {
	// Append \r\n\r\n to make net/mail.ReadMessage happy.
	// net/mail requires a proper header+body input.
	full := make([]byte, 0, len(hdrBytes)+4)
	full = append(full, hdrBytes...)
	full = append(full, '\r', '\n', '\r', '\n')
	nmsg, err := mail.ReadMessage(bytes.NewReader(full))
	if err != nil {
		return NewHeaders(), err
	}
	return mimeHeaderToHeaders(textproto.MIMEHeader(nmsg.Header)), nil
}

// findBodyStart returns the byte offset of the first byte after the
// header/body separator, the first empty line of raw. Returns len(raw)
// when there is none.
func findBodyStart(raw []byte) int64 {
	if _, bodyStart := findHdrEnd(raw, 0); bodyStart >= 0 {
		return int64(bodyStart)
	}
	return int64(len(raw))
}

// decodeTextPart CTE-decodes and charset-converts the raw encoded body of a text part.
// contentType is the MIME content type (e.g. "text/html") used for charset reconciliation.
// Returns text (capped), full decoded size, truncation flag, non-fatal warnings, and any fatal error.
func (w *mimeWalker) decodeTextPart(raw []byte, cteLower, charset, contentType string, idx int) (text string, size int64, truncated bool, decErrs []string, parseErr error) {
	cteDecoded, warn, parseErr := decodeCTEBytes(raw, cteLower, w.opts.StrictBase64, w.opts.StrictQP, idx)
	if parseErr != nil {
		return "", 0, false, nil, parseErr
	}
	if warn != "" {
		decErrs = append(decErrs, warn)
	}
	size = int64(len(cteDecoded))

	// For text/html parts: reconcile the MIME-declared charset with the
	// in-document HTML meta charset. Two real-world mislabelling patterns are
	// handled here (see #130 and #250).
	effectiveCharset := charset
	switch {
	case contentType == "text/html" && isLatinSingleByteCharset(charset) && isUTF8OrASCII(string(cteDecoded)):
		// #130: a common pattern is a sender that misdeclares
		// charset=ISO-8859-1 in the MIME header while the document bytes are
		// actually valid UTF-8 and a <meta charset> inside the document
		// correctly says UTF-8. The Windows-1252 decoder (htmlindex's
		// canonical ISO-8859-1) would then produce mojibake that happens to
		// be valid UTF-8 (e.g. 0xC3 0xBC -> "Ã¼"), silently bypassing the
		// isUTF8OrASCII guard.
		//
		// When the MIME charset is a single-byte Latin encoding, the
		// CTE-decoded bytes are valid UTF-8, AND an HTML meta in the
		// document declares UTF-8, we trust the meta and skip the charset
		// conversion — the bytes are used as-is.
		//
		// The check is conservative: if the bytes are NOT valid UTF-8 (a
		// genuinely ISO-8859-1 document with high-range bytes like 0xFC for
		// ü) the condition is false and the original conversion path runs
		// unchanged.
		if metaCS := extractHTMLMetaCharset(cteDecoded); isUTF8Charset(metaCS) {
			effectiveCharset = "utf-8" // charsetDecoder returns nil for utf-8; conversion is skipped
		}

	case contentType == "text/html" && charset == "":
		// #250: no charset parameter on the MIME Content-Type at all (RFC
		// 2045 would default this to us-ascii, which convertCharset treats
		// as a no-op pass-through). Real-world unlabelled HTML mail is
		// virtually never pure ASCII with 8-bit bytes that are meant to be
		// interpreted literally, so: first trust an in-document meta
		// charset if the document declares one and the bytes decode
		// cleanly under it; otherwise, for 8-bit bytes, fall back to
		// Windows-1252 (ISO-8859-1 superset) rather than leaving the raw
		// bytes as invalid UTF-8.
		if metaCS := extractHTMLMetaCharset(cteDecoded); metaCS != "" && !isUTF8Charset(metaCS) {
			if _, err := convertCharset(cteDecoded, metaCS); err == nil {
				effectiveCharset = metaCS
			}
		} else if metaCS == "" && !isUTF8OrASCII(string(cteDecoded)) {
			effectiveCharset = "windows-1252"
		}
		// metaCS == "utf-8", or the bytes are already valid UTF-8/ASCII:
		// leave effectiveCharset == "" so convertCharset is a no-op.
	}

	// Charset-convert to UTF-8.
	utf8Bytes, charsetErr := convertCharset(cteDecoded, effectiveCharset)
	if charsetErr != nil {
		if w.opts.StrictCharset {
			return "", 0, false, nil, &ParseError{
				Reason:    ReasonUnknownCharset,
				Message:   fmt.Sprintf("declared charset %q did not decode cleanly: %v", charset, charsetErr),
				PartIndex: idx,
			}
		}
		decErrs = append(decErrs, fmt.Sprintf("charset %q: %v", charset, charsetErr))
		utf8Bytes = cteDecoded // best effort: use raw bytes
	}

	utf8Text := string(utf8Bytes)

	// Validate UTF-8 when strictness is on.
	if w.opts.StrictCharset && charset != "" && !isUTF8OrASCII(utf8Text) {
		return "", 0, false, nil, &ParseError{
			Reason:    ReasonUnknownCharset,
			Message:   fmt.Sprintf("declared charset %q did not decode cleanly", charset),
			PartIndex: idx,
		}
	}

	// Cap to MaxTextPartBytes.
	if int64(len(utf8Text)) > w.opts.MaxTextPartBytes {
		cut := int(w.opts.MaxTextPartBytes)
		// Retreat to a UTF-8 rune boundary.
		for cut > 0 && (utf8Text[cut]&0xC0) == 0x80 {
			cut--
		}
		return utf8Text[:cut], size, true, decErrs, nil
	}
	return utf8Text, size, false, decErrs, nil
}

// countDecodedSize counts the decoded byte length of raw for a non-text leaf by
// streaming raw through the same decoder that OpenBody uses. This guarantees
// Part.Size == the number of bytes a caller reading OpenBody would obtain,
// which is the invariant checked by FuzzParse/checkOpenBody.
//
// The previous implementation called decodeCTEBytes (a batch decoder) whose
// lenient base64 path returned raw bytes on total failure while OpenBody's
// streaming base64.NewDecoder decoded the valid prefix — two divergent paths on
// malformed input that triggered the FuzzParse crasher.
//
// For identity CTEs the raw length is returned directly (no re-encoding).
// In strict mode the batch decoder is consulted first so malformed input still
// produces a fatal ParseError rather than a silent size mismatch.
func (w *mimeWalker) countDecodedSize(raw []byte, cteLower string, idx int) (size int64, decErrs []string, parseErr error) {
	switch cteLower {
	case "", "7bit", "8bit", "binary":
		return int64(len(raw)), nil, nil
	}

	// Strict-mode pre-check: propagate a ParseError for malformed encoding so
	// callers that set StrictBase64/StrictQP still get a fatal error.  For valid
	// input this path also runs, but the subsequent streaming count will agree
	// (both decoders are identical on well-formed data).
	if (cteLower == "base64" && w.opts.StrictBase64) || (cteLower == "quoted-printable" && w.opts.StrictQP) {
		_, warn, perr := decodeCTEBytes(raw, cteLower, w.opts.StrictBase64, w.opts.StrictQP, idx)
		if perr != nil {
			return 0, nil, perr
		}
		if warn != "" {
			decErrs = append(decErrs, warn)
		}
	}

	// Count bytes via the streaming OpenBody decoder so Part.Size is by
	// construction equal to what OpenBody yields.  openBodyDecoder with
	// isText=false never returns a non-nil error for any CTE, so the error
	// return is not checked here.
	r, _ := openBodyDecoder(bytes.NewReader(raw), cteLower, "", false)
	n, copyErr := io.Copy(io.Discard, r)
	r.Close()
	if copyErr != nil {
		// Non-fatal: record the decode warning; Size is the bytes decoded so far,
		// exactly matching what a caller of OpenBody + io.Copy would see before
		// the error causes them to stop reading.
		decErrs = append(decErrs, fmt.Sprintf("decode error (partial read): %v", copyErr))
	}
	return n, decErrs, nil
}

// decodeCTEBytes decodes b according to its Content-Transfer-Encoding.
// For base64 and quoted-printable it returns the decoded bytes; for identity
// encodings it returns b unmodified. strict* controls whether errors are fatal.
func decodeCTEBytes(b []byte, cteLower string, strictBase64, strictQP bool, partIdx int) (decoded []byte, warn string, parseErr error) {
	switch cteLower {
	case "base64":
		stripped := stripBase64Whitespace(b)
		decoded, err := base64.StdEncoding.DecodeString(string(stripped))
		if err != nil {
			if strictBase64 {
				return nil, "", &ParseError{
					Reason:    ReasonMalformedBase64,
					Message:   err.Error(),
					PartIndex: partIdx,
				}
			}
			decoded, warn = lenientBase64Decode(stripped)
		}
		return decoded, warn, nil

	case "quoted-printable":
		decoded, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(b)))
		if err != nil {
			if strictQP {
				return nil, "", &ParseError{
					Reason:    ReasonMalformedQP,
					Message:   err.Error(),
					PartIndex: partIdx,
				}
			}
			warn = fmt.Sprintf("quoted-printable decode error: %v", err)
			decoded = b // fallback to raw
		}
		return decoded, warn, nil

	default:
		return b, "", nil
	}
}

// stripBase64Whitespace removes ASCII whitespace (CR LF SP HT) from base64 input.
func stripBase64Whitespace(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			out = append(out, c)
		}
	}
	return out
}

// lenientBase64Decode attempts to salvage a malformed base64 payload by stripping
// all non-alphabet characters and re-decoding. Returns best-effort decoded bytes
// and a warning message.
func lenientBase64Decode(b []byte) ([]byte, string) {
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/="
	cleaned := make([]byte, 0, len(b))
	for _, c := range b {
		if strings.IndexByte(alpha, c) >= 0 {
			cleaned = append(cleaned, c)
		}
	}
	for len(cleaned)%4 != 0 {
		cleaned = append(cleaned, '=')
	}
	decoded, err := base64.StdEncoding.DecodeString(string(cleaned))
	if err != nil {
		return b, fmt.Sprintf("base64 lenient decode failed: %v", err)
	}
	return decoded, "base64: invalid characters stripped in lenient mode"
}

// convertCharset converts src from the named charset to UTF-8.
// If charset is empty, "utf-8", "utf8", "us-ascii", "ascii", or "7bit", src
// is returned unchanged (it is already ASCII/UTF-8). Returns an error if the
// charset is unknown or conversion fails.
func convertCharset(src []byte, charset string) ([]byte, error) {
	dec := charsetDecoder(charset)
	if dec == nil {
		return src, nil
	}
	decoded, _, err := transform.Bytes(dec, src)
	if err != nil {
		return nil, fmt.Errorf("charset decode %q: %w", charset, err)
	}
	return decoded, nil
}

// fallbackContentType returns the Content-Type to assume for a part (or
// the whole message) whose own Content-Type header is missing or fails to
// parse, given that part's raw Content-Transfer-Encoding value.
//
// RFC 2045 §5.2 defaults an absent Content-Type to text/plain;
// charset=us-ascii, and that remains the default here for anything that
// isn't declared base64. A base64-encoded body under an invalid Content-
// Type, though, is virtually never legitimate 7-bit text -- it is the
// signature of a binary payload whose header got mangled (issue #324: a
// remote image server answering the malformed "Content-Type: image/"
// header, which extimg's internalizer wrote onto the rebuilt part
// unchanged pre-fix). Running such bytes through the text/plain decode
// path either silently misrepresents an opaque binary payload as body
// text, or -- under ParseOptions.StrictCharset -- fails the parse
// outright when the bytes don't happen to decode cleanly as the declared
// charset. Defaulting to application/octet-stream instead makes the part
// an opaque binary leaf: no charset conversion runs, and Part.IsText()
// correctly reports false, so callers that build a message's body
// preview, extracted text, or classifier excerpt from "the text parts"
// skip it instead of reading raw image bytes as text.
//
// This is a read-time tolerance, not a migration: it changes how a
// stored message is *parsed* going forward. A message already stored
// with a mislabelled-and-duplicated part is unaffected by any earlier
// audit/log entry recorded at ingest time, and needs its own repair pass
// if one is warranted (see issue #324's analysis comment for the
// prevention-vs-repair distinction).
func fallbackContentType(cte string) (mediaType string, params map[string]string) {
	if strings.EqualFold(strings.TrimSpace(cte), "base64") {
		return "application/octet-stream", nil
	}
	return "text/plain", map[string]string{"charset": "us-ascii"}
}

// parseContentType parses a Content-Type or Content-Disposition header value.
// Returns empty strings + nil map on error or empty input.
func parseContentType(v string) (mediaType string, params map[string]string, err error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil, fmt.Errorf("empty")
	}
	mt, ps, err := mime.ParseMediaType(v)
	if err != nil {
		return "", nil, err
	}
	return strings.ToLower(mt), ps, nil
}

// parseDisposition maps a raw Content-Disposition media-type string to our enum.
func parseDisposition(raw string) Disposition {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "inline":
		return DispositionInline
	case "attachment":
		return DispositionAttachment
	default:
		return DispositionUnknown
	}
}

// extractFilename returns the filename for a part by checking the
// Content-Disposition filename= parameter first, then Content-Type name=.
func extractFilename(ctParams, dispParams map[string]string) string {
	if fn := dispParams["filename"]; fn != "" {
		return decodeHeaderWord(fn)
	}
	if fn := ctParams["name"]; fn != "" {
		return decodeHeaderWord(fn)
	}
	return ""
}

// newHeaderWordDecoder returns a mime.WordDecoder configured to resolve RFC
// 2047 encoded-word charsets via the shared htmlindex-backed registry (see
// headerCharsetReader, re #257). Every header-decoding call site in this
// package uses this constructor so Subject, From/To/Cc/Bcc/Reply-To/Sender
// display names, and In-Reply-To/References all recognize the same charsets
// the body decoder does.
func newHeaderWordDecoder() *mime.WordDecoder {
	return &mime.WordDecoder{CharsetReader: headerCharsetReader}
}

// DecodeHeader decodes an RFC 2047 encoded-word header value (Subject, a
// display name, an X-header, ...) via the same htmlindex-backed charset
// registry the body decoder uses, falling back to the raw header text
// instead of blanking it when decoding cannot proceed. Every header-decode
// call site in the tree should route through this rather than constructing
// its own zero-value mime.WordDecoder, whose nil CharsetReader blanks the
// whole header on the first htmlindex-unknown-to-stdlib charset such as
// ISO-8859-15 or windows-1252 (re #257, re #259).
func DecodeHeader(header string) string {
	return decodeHeaderOrRaw(newHeaderWordDecoder(), header)
}

// decodeHeaderOrRaw decodes header via wd.DecodeHeader, falling back to the
// raw header text (rather than "") on the rare residual error -- headerCharsetReader
// itself never errors, but a future CharsetReader change or an internal
// mime.WordDecoder ordering error should still degrade gracefully instead of
// blanking the header (re #257).
func decodeHeaderOrRaw(wd *mime.WordDecoder, header string) string {
	decoded, err := wd.DecodeHeader(header)
	if err != nil {
		return header
	}
	return decoded
}

// decodeHeaderWord applies RFC 2047 encoded-word decoding to a MIME parameter
// value. The decoded output is stripped of any NUL byte the decoding may
// have synthesized (base64/quoted-printable content the wire-form encoded
// word does not itself contain a literal NUL for) -- see stripNUL.
func decodeHeaderWord(v string) string {
	wd := newHeaderWordDecoder()
	return stripNUL(decodeHeaderOrRaw(wd, v))
}

// mimeHeaderToHeaders converts a textproto.MIMEHeader to our Headers type.
func mimeHeaderToHeaders(src textproto.MIMEHeader) Headers {
	h := NewHeaders()
	for k, vs := range src {
		for _, v := range vs {
			h.add(k, v)
		}
	}
	return h
}

// buildEnvelopeFromHeaders constructs an Envelope from parsed message headers.
func buildEnvelopeFromHeaders(h Headers, decodedSubject string, wd *mime.WordDecoder) Envelope {
	out := Envelope{
		Subject:    stripNUL(decodedSubject),
		MessageID:  strings.TrimSpace(h.Get("Message-ID")),
		Date:       h.Get("Date"),
		InReplyTo:  splitMessageIDs(decodeHeaderWord(h.Get("In-Reply-To"))),
		References: splitMessageIDs(decodeHeaderWord(h.Get("References"))),
	}

	// parseAddrField decodes RFC 2047 encoded words in the phrase (display
	// name) portion of an address list before handing the result to
	// mail.ParseAddressList. Decoding untrusted base64/quoted-printable
	// content can synthesize a NUL byte that was never present as a literal
	// byte on the wire (and so was not caught by Headers.add's sanitizer),
	// which then lands in the resulting Address.Name. stripNUL here, and
	// again defensively in derefAddrs, closes that (re #244,
	// FuzzParseHeadersOnly: Envelope.From[].Name contains a NUL byte).
	parseAddrField := func(raw string) []mail.Address {
		decoded := stripNUL(decodeHeaderOrRaw(wd, raw))
		if addrs, err := mail.ParseAddressList(decoded); err == nil {
			return derefAddrs(addrs)
		}
		// Lenient fallback: try raw.
		return parseAddrsLenient(raw)
	}

	out.From = parseAddrField(h.Get("From"))
	out.To = parseAddrField(h.Get("To"))
	out.Cc = parseAddrField(h.Get("Cc"))
	out.Bcc = parseAddrField(h.Get("Bcc"))
	out.ReplyTo = parseAddrField(h.Get("Reply-To"))

	if raw := h.Get("Sender"); raw != "" {
		decoded := stripNUL(decodeHeaderOrRaw(wd, raw))
		if addrs, err := mail.ParseAddressList(decoded); err == nil && len(addrs) > 0 {
			a := *addrs[0]
			a.Name = stripNUL(a.Name)
			a.Address = stripNUL(a.Address)
			out.Sender = &a
		}
	}

	return out
}

// ParseAddressListHeader parses the raw value of an address header
// (From, Sender, ...) as an RFC 5322 address-list with RFC 6532 UTF-8.
// RFC 2047 encoded words are decoded only where the grammar allows them,
// so an encoded word cannot change which addresses the field names.
// Groups are flattened to their members. A value that does not parse is
// an error; an empty group yields no addresses.
func ParseAddressListHeader(raw string) ([]mail.Address, error) {
	p := mail.AddressParser{WordDecoder: newHeaderWordDecoder()}
	addrs, err := p.ParseList(raw)
	if err != nil {
		return nil, fmt.Errorf("mailparse: address list: %w", err)
	}
	return derefAddrs(addrs), nil
}

// derefAddrs dereferences mail.ParseAddressList's []*mail.Address into a
// plain slice. Name and Address are stripped of any NUL byte as a second
// line of defense: callers are expected to have already sanitized the
// decoded string handed to mail.ParseAddressList, but every address-list
// call site funnels through here, so this is the one place that guarantees
// the invariant holds regardless of what future callers do.
func derefAddrs(in []*mail.Address) []mail.Address {
	if len(in) == 0 {
		return nil
	}
	out := make([]mail.Address, 0, len(in))
	for _, a := range in {
		if a == nil {
			continue
		}
		out = append(out, mail.Address{Name: stripNUL(a.Name), Address: stripNUL(a.Address)})
	}
	return out
}

// parseAddrsLenient tolerates malformed address headers.
func parseAddrsLenient(s string) []mail.Address {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	addrs, err := mail.ParseAddressList(s)
	if err != nil {
		return nil
	}
	return derefAddrs(addrs)
}

// splitMessageIDs extracts angle-bracketed Message-IDs from a References / In-Reply-To value.
func splitMessageIDs(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for i := 0; i < len(s); i++ {
		if s[i] != '<' {
			continue
		}
		j := strings.IndexByte(s[i:], '>')
		if j <= 0 {
			break
		}
		out = append(out, s[i:i+j+1])
		i += j
	}
	return out
}

// readCapped reads at most limit+1 bytes so we can distinguish exactly-at-limit
// from over. When the input exceeds limit, tooLarge is true and buf still
// holds the limit+1 bytes read (the caller uses them to recover the header
// block rather than discarding the input outright).
func readCapped(r io.Reader, limit int64) (buf []byte, tooLarge bool, err error) {
	if limit <= 0 {
		limit = DefaultMaxSize
	}
	lr := io.LimitReader(r, limit+1)
	buf, err = io.ReadAll(lr)
	if err != nil {
		return nil, false, &ParseError{Reason: ReasonReaderError, Message: "read input", PartIndex: -1, Cause: err}
	}
	if int64(len(buf)) > limit {
		return buf, true, nil
	}
	return buf, false, nil
}

// ParseHeadersOnly extracts the RFC 5322 headers and the Envelope built from
// them, without walking the MIME body tree, so a caller that only needs
// Date/From/Subject/Message-ID never has to buffer or parse a message body.
// raw need only contain the header block terminated by a blank line (a
// trailing body, if present, is ignored); it may also be exactly the header
// bytes with no terminator, in which case the caller appends its own
// blank-line separator before calling this. The returned Message's Body is
// the zero Part and its Size is not set.
func ParseHeadersOnly(raw []byte) (Message, error) {
	return parseHeadersOnly(raw)
}

// parseHeadersOnly is ParseHeadersOnly's implementation, also used by Parse
// when the full message exceeds ParseOptions.MaxSize: the header block is
// always far smaller than the cap, so From/Subject/Message-ID survive even
// though the body itself cannot be parsed.
func parseHeadersOnly(raw []byte) (Message, error) {
	nmsg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return Message{}, err
	}
	hdrs := mimeHeaderToHeaders(textproto.MIMEHeader(nmsg.Header))

	wd := newHeaderWordDecoder()
	rawSubject := hdrs.Get("Subject")
	subject := decodeHeaderOrRaw(wd, rawSubject)

	arVals := hdrs.GetAll("Authentication-Results")

	return Message{
		Headers:        hdrs,
		AuthResultsRaw: strings.Join(arVals, ", "),
		Envelope:       buildEnvelopeFromHeaders(hdrs, subject, wd),
	}, nil
}

// findOverlongHeaderLine scans the header section and returns the 1-based line
// number of the first line exceeding max bytes (CRLF excluded), or 0.
func findOverlongHeaderLine(raw []byte, max int) int {
	end := headerEnd(raw)
	if end <= 0 {
		end = len(raw)
	}
	line := 1
	lineStart := 0
	for i := 0; i < end; i++ {
		if raw[i] == '\n' {
			ll := i - lineStart
			if ll > 0 && raw[i-1] == '\r' {
				ll--
			}
			if ll > max {
				return line
			}
			line++
			lineStart = i + 1
		}
	}
	return 0
}

// headerEnd returns the byte offset of the blank-line separator that ends the
// header block, or -1 when absent.
func headerEnd(raw []byte) int {
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		return i
	}
	if i := bytes.Index(raw, []byte("\n\n")); i >= 0 {
		return i
	}
	return -1
}

// isUTF8OrASCII reports whether s is valid UTF-8 (fast path using range).
func isUTF8OrASCII(s string) bool {
	for _, r := range s {
		if r == '�' {
			return !hasRawInvalidUTF8(s)
		}
	}
	return true
}

// hasRawInvalidUTF8 performs strict byte-level UTF-8 validation.
func hasRawInvalidUTF8(s string) bool {
	for i := 0; i < len(s); {
		b := s[i]
		switch {
		case b < 0x80:
			i++
		case b < 0xC2:
			return true
		case b < 0xE0:
			if i+1 >= len(s) || s[i+1]&0xC0 != 0x80 {
				return true
			}
			i += 2
		case b < 0xF0:
			if i+2 >= len(s) || s[i+1]&0xC0 != 0x80 || s[i+2]&0xC0 != 0x80 {
				return true
			}
			i += 3
		case b < 0xF5:
			if i+3 >= len(s) || s[i+1]&0xC0 != 0x80 || s[i+2]&0xC0 != 0x80 || s[i+3]&0xC0 != 0x80 {
				return true
			}
			i += 4
		default:
			return true
		}
	}
	return false
}
