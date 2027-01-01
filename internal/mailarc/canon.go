package mailarc

import (
	"bufio"
	"bytes"
	"hash"
	"io"
	"strings"
)

// This file holds the RFC 6376 canonicalisation and signing-input rules
// the sealer and the verifier share. All of it works on octets: header
// and body bytes outside UTF-8 are hashed as received.

// headerFields splits a header block into its fields. A folded field keeps
// its folding, with CRLF line breaks, and has no trailing CRLF.
func headerFields(header []byte) []string {
	var out []string
	var cur []string
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.Join(cur, "\r\n"))
			cur = cur[:0]
		}
	}
	for _, ln := range strings.Split(strings.ReplaceAll(string(header), "\r\n", "\n"), "\n") {
		if ln == "" {
			continue
		}
		if ln[0] != ' ' && ln[0] != '\t' {
			flush()
		}
		cur = append(cur, ln)
	}
	flush()
	return out
}

// canonHeader canonicalises one field, CRLF terminated: relaxed per RFC
// 6376 section 3.4.2, otherwise simple per section 3.4.1.
func canonHeader(field string, relaxed bool) string {
	if relaxed {
		return relaxHeader(field)
	}
	return field + "\r\n"
}

// relaxHeader implements RFC 6376 section 3.4.2 relaxed header
// canonicalisation: lowercase the field name, strip whitespace around
// ":", unfold, collapse runs of WSP to a single space, strip trailing
// whitespace, terminate with CRLF.
func relaxHeader(line string) string {
	line = strings.TrimRight(line, "\r\n")
	name, value, ok := strings.Cut(line, ":")
	if !ok {
		return strings.ToLower(strings.TrimSpace(line)) + ":\r\n"
	}
	name = strings.ToLower(strings.TrimSpace(name))
	value = strings.Trim(collapseWSP(value), " ")
	return name + ":" + value + "\r\n"
}

// collapseWSP replaces each run of space, tab, CR and LF with one space.
func collapseWSP(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevWS := false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case ' ', '\t', '\r', '\n':
			if !prevWS {
				b.WriteByte(' ')
			}
			prevWS = true
		default:
			b.WriteByte(c)
			prevWS = false
		}
	}
	return b.String()
}

// writeSignedHeaders feeds the canonical form of the header fields named
// by keys into h. Fields absent from the message contribute nothing (RFC
// 6376 section 5.4.2). The signature field follows into the same hash.
func writeSignedHeaders(h hash.Hash, header []byte, keys []string, relaxed bool) {
	picker := newHeaderPicker(header)
	for _, k := range keys {
		if f := picker.Pick(k); f != "" {
			h.Write([]byte(canonHeader(f, relaxed)))
		}
	}
}

// canonicaliseBody streams body into w in relaxed (RFC 6376 section
// 3.4.4) or simple (section 3.4.3) form. Both drop trailing empty lines
// and end each line with CRLF; an empty body is empty in relaxed form and
// a single CRLF in simple form.
func canonicaliseBody(body io.Reader, w io.Writer, relaxed bool) error {
	br := bufio.NewReaderSize(body, 4096)
	// Empty lines are held back until a non-empty line follows them.
	pending := 0
	wrote := false
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			text := string(bytes.TrimRight(line, "\r\n"))
			if relaxed {
				text = collapseWSP(strings.TrimRight(text, " \t"))
			}
			if text == "" {
				pending++
			} else {
				for ; pending > 0; pending-- {
					if _, werr := io.WriteString(w, "\r\n"); werr != nil {
						return werr
					}
				}
				if _, werr := io.WriteString(w, text+"\r\n"); werr != nil {
					return werr
				}
				wrote = true
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if !wrote && !relaxed {
		_, err := io.WriteString(w, "\r\n")
		return err
	}
	return nil
}

// parseCanonicalization reads a c= tag. Absent parts are simple (RFC 6376
// section 3.5).
func parseCanonicalization(tag string) (headerRelaxed, bodyRelaxed bool, ok bool) {
	h, b, _ := strings.Cut(strings.ToLower(stripWhitespaceB64(tag)), "/")
	if h == "" {
		h = "simple"
	}
	if b == "" {
		b = "simple"
	}
	valid := func(s string) bool { return s == "simple" || s == "relaxed" }
	return h == "relaxed", b == "relaxed", valid(h) && valid(b)
}

// signatureSkeleton returns the canonical form of an ARC-Seal or
// ARC-Message-Signature field as it enters its own signing input: the b=
// value deleted and no trailing CRLF.
func signatureSkeleton(field string, relaxed bool) string {
	return strings.TrimSuffix(canonHeader(stripBValue(field), relaxed), "\r\n")
}

// stripBValue deletes the value of the b= tag, with its surrounding
// whitespace, and leaves every other octet of the field in place.
func stripBValue(field string) string {
	name, value, ok := strings.Cut(field, ":")
	if !ok {
		return field
	}
	parts := strings.Split(value, ";")
	for i, part := range parts {
		k, _, sep := strings.Cut(part, "=")
		if sep && strings.EqualFold(strings.TrimSpace(k), "b") {
			parts[i] = k + "="
		}
	}
	return name + ":" + strings.Join(parts, ";")
}
