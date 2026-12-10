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
		{"plain decoded zwnj", CollapseWhitespace("Hallo ‌ ‌​⁠\ufeff­ Welt !"), "Hallo Welt !"},
		{"plain ampersand kept", CollapseWhitespace("Tom & Jerry &co"), "Tom & Jerry &co"},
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
