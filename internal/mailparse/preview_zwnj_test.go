package mailparse

import (
	"strings"
	"testing"
)

const zwnjRun = "&zwnj; &zwnj; &zwnj; &zwnj;"

// TestPreviewInvisibleAndEntityText pins the Email.preview policy: invisible
// characters never survive into the preview and entity text (single- or
// double-encoded, in HTML or text/plain) is decoded (re #589).
func TestPreviewInvisibleAndEntityText(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"html entities", ExtractTextFromHTML("<html><body><div>Hallo&nbsp;Welt " + zwnjRun + "</div></body></html>"), "Hallo Welt"},
		{"html decoded zwnj mixed", ExtractTextFromHTML("<p>8 EUR&zwnj;&zwnj;&#8203;&#65279;&shy; Rabatt</p>"), "8 EUR Rabatt"},
		{"html double encoded", ExtractTextFromHTML("<p>Hallo &amp;zwnj; &amp;zwnj; &amp;nbsp; Welt</p>"), "Hallo Welt"},
		{"plain entity text", CollapseWhitespace("Hallo " + zwnjRun + " &nbsp; Welt"), "Hallo Welt"},
		{"plain decoded zwnj", CollapseWhitespace("Hallo \u200c \u200c\u200b\u2060\ufeff\u00ad Welt\u00a0!"), "Hallo Welt !"},
		{"plain ampersand kept", CollapseWhitespace("Tom & Jerry &co"), "Tom & Jerry &co"},
		{"double-encoded zwj and shy", CollapseWhitespace("a &amp;zwj; &amp;shy; &#x34F; &#847; &#8204; &#xFEFF; &#65279; &#160; b"), "a b"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: got %q want %q", c.name, c.got, c.want)
		}
		if c.name != "plain ampersand kept" && strings.Contains(c.got, "&") {
			t.Errorf("%s: entity text leaked: %q", c.name, c.got)
		}
	}
}

// TestPreviewKeepsMeaningfulCharacters pins what the padding policy must
// not touch: ZWJ inside emoji sequences, bidi marks in RTL text, and every
// entity outside the padding set.
func TestPreviewKeepsMeaningfulCharacters(t *testing.T) {
	cases := []struct{ name, got, want string }{
		{"emoji zwj sequence", CollapseWhitespace("\U0001F468\u200d\U0001F469\u200d\U0001F467 family"), "\U0001F468\u200d\U0001F469\u200d\U0001F467 family"},
		{"zwj padding between spaces", CollapseWhitespace("a \u200d \u200d b"), "a b"},
		{"zwj at edges", CollapseWhitespace("\u200dab\u200d"), "ab"},
		{"zwj next to other padding", CollapseWhitespace("a\u200c\u200db"), "ab"},
		{"RTL marks kept", CollapseWhitespace("\u200f\u05e9\u05dc\u05d5\u05dd\u200e 123 \u061c"), "\u200f\u05e9\u05dc\u05d5\u05dd\u200e 123 \u061c"},
		{"html double-encoded markup literal", ExtractTextFromHTML("<p>&amp;lt;b&amp;gt;</p>"), "&lt;b&gt;"},
		{"html lt gt literal", ExtractTextFromHTML("<p>&lt;b&gt; &amp;amp; x</p>"), "<b> &amp; x"},
		{"plain quotes html", CollapseWhitespace("write &lt;b&gt; and &amp; &copy; &#65;"), "write &lt;b&gt; and &amp; &copy; &#65;"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: got %q want %q", c.name, c.got, c.want)
		}
	}
}

// TestBodyPreviewPromotionalMIME runs a raw promotional multipart/alternative
// message, preheader padded with &zwnj; runs in both parts, through Parse and
// BodyPreview (the computation behind ingest, the bodymeta worker and
// recompute-bodymeta).
func TestBodyPreviewPromotionalMIME(t *testing.T) {
	pad := strings.Repeat("&zwnj;&nbsp;", 40)
	raw := "From: Shop <news@shop.example>\r\n" +
		"To: a@example.test\r\n" +
		"Subject: 8 EUR Rabatt\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/alternative; boundary=\"b\"\r\n\r\n" +
		"--b\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" +
		"Shop " + pad + "\r\n" +
		"--b\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
		"<html><body><div>Shop " + pad + "</div></body></html>\r\n" +
		"--b--\r\n"
	check := func(name, raw string) {
		m, err := Parse(strings.NewReader(raw), NewLenientParseOptions())
		if err != nil {
			t.Fatalf("%s: Parse: %v", name, err)
		}
		if got := BodyPreview(m, 256); got != "Shop" {
			t.Errorf("%s: BodyPreview = %q, want %q", name, got, "Shop")
		}
	}
	check("plain+html", raw)
	// HTML-only variant, double-encoded padding.
	htmlOnly := strings.Replace(raw, "text/plain", "text/html", 1)
	htmlOnly = strings.Replace(htmlOnly, "Shop "+pad+"\r\n--b\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<html>", "<html>", 1)
	check("html-only", strings.Replace(htmlOnly, "&zwnj;", "&amp;zwnj;", -1))
}
