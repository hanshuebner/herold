package mailparse

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// ExtractTextFromHTML parses htmlSrc and returns its visible text: tags are
// stripped, entities are decoded (x/net/html's parser does this for every
// TextNode), <head> (title/meta/link/etc.), <script>/<style> content, and
// comments are dropped, and runs of whitespace collapse to single spaces
// with the result trimmed. This is the shared computation behind the JMAP
// Email.preview field for HTML-only messages (re #263) so that every
// computation site -- the opportunistic Email/get persist, Email/parse, and
// the background body-meta backfill worker -- derives the same
// human-readable summary instead of leaking raw markup.
//
// html.Parse is a lenient, best-effort HTML5 parser: it does not error on
// malformed markup (unclosed tags, stray text, missing doctype), so this
// function is safe to call on arbitrary sender-supplied HTML mail bodies.
// It only returns "" when htmlSrc itself carries no extractable text.
func ExtractTextFromHTML(htmlSrc string) string {
	doc, err := html.Parse(strings.NewReader(htmlSrc))
	if err != nil {
		return ""
	}
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch strings.ToLower(n.Data) {
			case "script", "style", "head":
				// Skip element content entirely -- html.Parse always
				// synthesizes a <head> (title/meta/link/...) even for
				// a bare HTML fragment, and none of script/style/head
				// is visible page text.
				return
			}
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			// A space separates adjacent text nodes so that
			// "<p>a</p><p>b</p>" does not collapse into "ab";
			// the whitespace-collapse pass below normalises any
			// resulting doubled spaces.
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return CollapseWhitespace(b.String())
}

// CollapseWhitespace first decodes the preheader-padding entities and drops
// zero-width padding characters (see paddingEntity, isPaddingInvisible),
// then collapses every run of whitespace in s (spaces, tabs,
// CR, LF) to a single space and trims leading/trailing whitespace, per
// strings.Fields' definition of whitespace. This is the single whitespace
// policy behind the JMAP Email.preview field: ExtractTextFromHTML applies
// it to extracted HTML text, and mailparse.BodyPreview /
// previewFromValues (internal/protojmap/mail/email/render.go) apply it
// directly to text/plain body text. Applying it at every site makes the
// preview a clean single-line snippet regardless of the source's line
// endings -- CRLF, LF, or the LF-only output of RFC 3676 format=flowed
// reflow -- so the two Email.preview computation sites agree byte-for-byte
// (re #265).
func CollapseWhitespace(s string) string {
	if strings.IndexByte(s, '&') >= 0 {
		s = paddingEntity.ReplaceAllStringFunc(s, func(m string) string {
			if rest, ok := strings.CutPrefix(m, "&amp;"); ok {
				m = "&" + rest
			}
			return html.UnescapeString(m)
		})
	}
	rs := []rune(s)
	out := make([]rune, 0, len(rs))
	for i, r := range rs {
		switch {
		case r == 0x00A0:
			out = append(out, ' ')
		case isPaddingInvisible(r):
			// dropped
		case r == 0x200D:
			// Zero width joiner glues emoji sequences and joins letters
			// in Indic/Arabic scripts; it is padding only when it does
			// not sit between two visible runes.
			if i > 0 && i+1 < len(rs) && isVisibleRune(rs[i-1]) && isVisibleRune(rs[i+1]) {
				out = append(out, r)
			}
		default:
			out = append(out, r)
		}
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

// paddingEntity matches the character references that preheader padding
// uses, in single- and double-encoded (&amp;-prefixed) form. Every other
// entity (&lt; &gt; &amp; ...) stays literal text, and a bare ampersand
// never matches.
var paddingEntity = regexp.MustCompile(`&(?:amp;)?(?:zwnj|zwj|nbsp|shy|#8203|#[xX]200[bB]|#847|#[xX]34[fF]|#8204|#[xX]200[cC]|#65279|#[xX][fF][eE][fF][fF]|#160);`)

// isPaddingInvisible reports whether r is a zero-width character that
// renders as nothing and is used for preheader padding: U+200B, U+200C,
// U+2060, U+FEFF, U+00AD, U+034F. Bidi marks (LRM/RLM/ALM) are retained.
func isPaddingInvisible(r rune) bool {
	switch r {
	case 0x00AD, 0x034F, 0x200B, 0x200C, 0x2060, 0xFEFF:
		return true
	}
	return false
}

func isVisibleRune(r rune) bool {
	return !unicode.IsSpace(r) && !isPaddingInvisible(r) && r != 0x200D
}
