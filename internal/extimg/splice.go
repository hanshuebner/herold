package extimg

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/hanshuebner/herold/internal/mailparse"
)

// leafEdit is the new HTML of one text/html leaf.
type leafEdit struct {
	part mailparse.Part
	html []byte
}

// unrewritable says why the decoded text of an HTML part cannot stand in
// for its stored body, or "" when it can.
func unrewritable(p mailparse.Part) string {
	switch {
	case p.TextTruncated:
		return "HTML part over the rewrite size limit"
	case len(p.DecodeErrors) > 0:
		return "HTML part does not decode cleanly"
	case !mailparse.KnownCharset(p.Charset):
		return "unknown charset"
	case !utf8.ValidString(p.Text):
		return "bytes do not match the declared charset"
	case strings.ContainsRune(p.Text, utf8.RuneError) && !utf8Label(p.Charset):
		return "charset conversion lost bytes"
	}
	return ""
}

func utf8Label(charset string) bool {
	c := strings.ToLower(strings.TrimSpace(charset))
	return c == "utf-8" || c == "utf8"
}

// splicer applies leaf edits and image placements to the bytes of one
// message.
type splicer struct {
	raw    []byte
	eol    string
	edits  map[string]leafEdit
	groups map[string][]inlinePart
	// added holds the Content-IDs of the inserted image parts.
	added map[string]bool
	cfg   Config
	dkim  DKIMVerdict
}

// splice returns the message with the edits applied, after verifying
// that it holds everything the original does.
func splice(
	src io.ReaderAt,
	size int64,
	msg mailparse.Message,
	edits map[string]leafEdit,
	groups map[string][]inlinePart,
	cfg Config,
	verdict DKIMVerdict,
) ([]byte, error) {
	raw := make([]byte, size)
	if _, err := src.ReadAt(raw, 0); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read: %w", err)
	}
	s := &splicer{raw: raw, eol: "\n", edits: edits, groups: groups,
		added: map[string]bool{}, cfg: cfg, dkim: verdict}
	if i := bytes.IndexByte(raw, '\n'); i > 0 && raw[i-1] == '\r' {
		s.eol = "\r\n"
	}
	for _, g := range groups {
		for _, in := range g {
			s.added[in.cid] = true
		}
	}
	out, err := s.message(msg.Body)
	if err != nil {
		return nil, err
	}
	if err := s.verify(msg.Body, out); err != nil {
		return nil, err
	}
	return out, nil
}

// span returns the part's offsets, checked against the message.
func (s *splicer) span(p mailparse.Part) (header, body, end int, err error) {
	h, b, e := p.Span()
	if h < 0 || b < h || e < b || e > int64(len(s.raw)) {
		return 0, 0, 0, errors.New("unclear part boundary")
	}
	return int(h), int(b), int(e), nil
}

// fields splits a header block into its fields, each with its
// continuation lines and line end, and the terminating empty line.
func fields(block []byte) (out [][]byte, blank []byte) {
	for len(block) > 0 {
		nl := bytes.IndexByte(block, '\n')
		if nl < 0 {
			nl = len(block) - 1
		}
		line := block[:nl+1]
		block = block[nl+1:]
		switch {
		case len(bytes.TrimRight(line, "\r\n")) == 0:
			return out, line
		case (line[0] == ' ' || line[0] == '\t') && len(out) > 0:
			last := out[len(out)-1]
			out[len(out)-1] = last[:len(last)+len(line)]
		default:
			out = append(out, line)
		}
	}
	return out, nil
}

func fieldName(f []byte) string {
	name, _, _ := bytes.Cut(f, []byte(":"))
	return strings.ToLower(strings.TrimSpace(string(name)))
}

// editHeader copies the block without the fields drop selects, followed
// by add and the empty line.
func (s *splicer) editHeader(block []byte, drop func(string) bool, add []string) []byte {
	kept, blank := fields(block)
	var out bytes.Buffer
	for _, f := range kept {
		if drop(fieldName(f)) {
			continue
		}
		out.Write(f)
		if !bytes.HasSuffix(f, []byte("\n")) {
			out.WriteString(s.eol)
		}
	}
	for _, a := range add {
		out.WriteString(a + s.eol)
	}
	if blank == nil {
		blank = []byte(s.eol)
	}
	out.Write(blank)
	return out.Bytes()
}

func isContentField(name string) bool {
	return name == "content-type" || name == "content-transfer-encoding" || name == "content-md5"
}

// content renders the header block and body of the part at path with the
// edits below it applied. changed is false when they are the stored ones.
func (s *splicer) content(p mailparse.Part, path []int) (header, body []byte, changed bool, err error) {
	h, b, e, err := s.span(p)
	if err != nil {
		return nil, nil, false, err
	}
	header, body = s.raw[h:b], s.raw[b:e]
	if ed, ok := s.edits[pathKey(path)]; ok {
		ct := "text/html; charset=utf-8"
		if v := p.Headers.Get("Content-Type"); v != "" {
			mt, params, perr := mime.ParseMediaType(v)
			if perr != nil || mt != "text/html" {
				return nil, nil, false, errors.New("unclear Content-Type")
			}
			params["charset"] = "utf-8"
			if ct = mime.FormatMediaType(mt, params); ct == "" {
				return nil, nil, false, errors.New("unclear Content-Type")
			}
		}
		var qp bytes.Buffer
		w := quotedprintable.NewWriter(&qp)
		if _, err := w.Write(ed.html); err != nil {
			return nil, nil, false, err
		}
		if err := w.Close(); err != nil {
			return nil, nil, false, err
		}
		body = qp.Bytes()
		if s.eol == "\n" {
			body = bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n"))
		}
		header = s.editHeader(header, isContentField,
			[]string{"Content-Type: " + ct, "Content-Transfer-Encoding: quoted-printable"})
		changed = true
	}

	var out []byte
	copied := b
	for i, c := range p.Children {
		cpath := appendPath(path, i)
		part, ok, err := s.part(c, cpath)
		if err != nil {
			return nil, nil, false, err
		}
		if !ok {
			continue
		}
		ch, _, ce, err := s.span(c)
		if err != nil || ch < copied || ce > e {
			return nil, nil, false, errors.New("unclear part boundary")
		}
		out = append(append(out, s.raw[copied:ch]...), part...)
		copied = ce
	}
	if out != nil {
		body = append(out, s.raw[copied:e]...)
		changed = true
	}
	return header, body, changed, nil
}

// part renders the non-root part at path.
func (s *splicer) part(p mailparse.Part, path []int) ([]byte, bool, error) {
	header, body, changed, err := s.content(p, path)
	if err != nil {
		return nil, false, err
	}
	imgs := s.groups[pathKey(path)]
	if len(imgs) == 0 {
		if !changed {
			return nil, false, nil
		}
		return slices.Concat(header, body), true, nil
	}
	if isRelated(p) {
		body, err = s.appendImages(p, body, imgs)
		return slices.Concat(header, body), true, err
	}
	boundary := sMakeBoundary()
	var out bytes.Buffer
	fmt.Fprintf(&out, "Content-Type: multipart/related; boundary=%q%s%s", boundary, s.eol, s.eol)
	s.wrap(&out, boundary, slices.Concat(header, body), imgs)
	return out.Bytes(), true, nil
}

// wrap writes the body of a multipart/related holding inner and images.
func (s *splicer) wrap(out *bytes.Buffer, boundary string, inner []byte, imgs []inlinePart) {
	out.WriteString("--" + boundary + s.eol)
	out.Write(inner)
	out.WriteString(s.eol)
	s.images(out, boundary, imgs)
	out.WriteString("--" + boundary + "--")
}

func (s *splicer) images(out *bytes.Buffer, boundary string, imgs []inlinePart) {
	var buf bytes.Buffer
	appendInlineParts(&buf, imgs, boundary)
	b := buf.Bytes()
	if s.eol == "\n" {
		b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	}
	out.Write(b)
}

func isRelated(p mailparse.Part) bool {
	return strings.EqualFold(p.ContentType, "multipart/related") && len(p.Children) > 0
}

// appendImages inserts the image parts before the closing delimiter of a
// multipart/related body.
func (s *splicer) appendImages(p mailparse.Part, body []byte, imgs []inlinePart) ([]byte, error) {
	boundary := extractMIMEBoundary(p.Headers.Get("Content-Type"))
	at := bytes.LastIndex(body, []byte("\n--"+boundary+"--"))
	if boundary == "" || at < 0 {
		return nil, errors.New("unclear multipart boundary")
	}
	var out bytes.Buffer
	out.Write(body[:at+1])
	s.images(&out, boundary, imgs)
	out.Write(body[at+1:])
	return out.Bytes(), nil
}

// message renders the whole message.
func (s *splicer) message(root mailparse.Part) ([]byte, error) {
	header, body, _, err := s.content(root, nil)
	if err != nil {
		return nil, err
	}
	kept, _ := fields(header)
	hasMIMEVersion := slices.ContainsFunc(kept, func(f []byte) bool { return fieldName(f) == "mime-version" })

	var add []string
	drop := func(name string) bool { return isMsgDroppedHeader(name, s.cfg) }
	if imgs := s.groups[pathKey(nil)]; len(imgs) > 0 {
		if isRelated(root) {
			if body, err = s.appendImages(root, body, imgs); err != nil {
				return nil, err
			}
		} else {
			// The content fields move from the message onto the
			// wrapped part.
			var inner bytes.Buffer
			own, _ := fields(header)
			for _, f := range own {
				if isContentField(fieldName(f)) {
					inner.Write(f)
				}
			}
			inner.WriteString(s.eol)
			inner.Write(body)
			boundary := sMakeBoundary()
			var wrapped bytes.Buffer
			s.wrap(&wrapped, boundary, inner.Bytes(), imgs)
			wrapped.WriteString(s.eol)
			body = wrapped.Bytes()
			drop = func(name string) bool { return isMsgDroppedHeader(name, s.cfg) || isContentField(name) }
			add = append(add, fmt.Sprintf("Content-Type: multipart/related; boundary=%q", boundary))
		}
	}
	if !hasMIMEVersion {
		add = append(add, "MIME-Version: 1.0")
	}
	host := s.cfg.HostHeader
	if host == "" {
		host = "herold"
	}
	add = append(add,
		"Authentication-Results: "+buildAuthResults(host, s.dkim),
		"X-Herold-Body-Modified: image-internalization")
	return slices.Concat(s.editHeader(header, drop, add), body), nil
}

// verify parses the rewritten message and compares its leaves with the
// original ones: edited leaves must read as the new HTML, every other
// leaf must have the same header and body bytes.
func (s *splicer) verify(orig mailparse.Part, out []byte) error {
	opts := mailparse.NewParseOptions()
	opts.StrictCharset = false
	opts.MaxSize = int64(len(out))
	opts.MaxTextPartBytes = int64(len(out))
	msg, err := mailparse.Parse(bytes.NewReader(out), opts)
	if err != nil {
		return fmt.Errorf("rewritten message does not parse: %w", err)
	}
	type leaf struct {
		part mailparse.Part
		path []int
	}
	var leaves func(p mailparse.Part, path []int, dst *[]leaf)
	leaves = func(p mailparse.Part, path []int, dst *[]leaf) {
		if len(p.Children) == 0 {
			if !s.added[strings.Trim(p.Headers.Get("Content-ID"), "<>")] {
				*dst = append(*dst, leaf{p, path})
			}
			return
		}
		for i, c := range p.Children {
			leaves(c, appendPath(path, i), dst)
		}
	}
	var before, after []leaf
	leaves(orig, nil, &before)
	leaves(msg.Body, nil, &after)
	if len(before) != len(after) {
		return errors.New("rewritten message has different parts")
	}
	sum := func(raw []byte, p mailparse.Part, root bool) ([32]byte, error) {
		h, b, e := p.Span()
		if h < 0 || b < h || e < b || e > int64(len(raw)) {
			return [32]byte{}, errors.New("unclear part boundary")
		}
		// The header of a single-part message is the message header,
		// which the rewrite edits.
		if root {
			h = b
		}
		return sha256.Sum256(raw[h:e]), nil
	}
	norm := func(t string) string { return strings.TrimRight(strings.ReplaceAll(t, "\r\n", "\n"), "\n") }
	for i, lf := range before {
		got := after[i]
		if ed, ok := s.edits[pathKey(lf.path)]; ok {
			if norm(got.part.Text) != norm(string(ed.html)) {
				return errors.New("rewritten HTML does not read back")
			}
			if !sameText(lf.part.Text, string(ed.html)) {
				return errors.New("rewrite changes the visible text")
			}
			continue
		}
		// A root leaf is wrapped when it gains images; a root that is
		// not edited never does.
		want, err := sum(s.raw, lf.part, lf.path == nil)
		if err != nil {
			return err
		}
		have, err := sum(out, got.part, lf.path == nil)
		if err != nil {
			return err
		}
		if want != have {
			return errors.New("rewrite changes another part")
		}
	}
	return nil
}

// sameText reports whether two HTML documents hold the same character
// data in the same order, ignoring layout whitespace.
func sameText(a, b string) bool {
	text := func(doc string) string {
		var sb strings.Builder
		z := html.NewTokenizer(strings.NewReader(doc))
		for {
			switch z.Next() {
			case html.ErrorToken:
				return sb.String()
			case html.TextToken:
				for _, r := range string(z.Text()) {
					if !strings.ContainsRune(" \t\r\n\f\x00", r) {
						sb.WriteRune(r)
					}
				}
			}
		}
	}
	return text(a) == text(b)
}
