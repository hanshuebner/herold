package protoadmin

import "testing"

// Browsers drop tabs and newlines from a URL, so a return_url holding a control
// character could name another origin.
func TestSafeReturnURL(t *testing.T) {
	for raw, want := range map[string]bool{
		"/#/mail": true, "/settings?tab=1": true,
		"": false, "https://evil.test/": false, "//evil.test/": false, "/\\evil.test/": false,
		"/\t/evil.test/": false, "/\n/evil.test/": false, "/\r/evil.test/": false,
		"/\x00": false, "/a\x7f": false, "/\u0085/evil.test/": false,
	} {
		if got := safeReturnURL(raw); got != want {
			t.Errorf("safeReturnURL(%q) = %v, want %v", raw, got, want)
		}
	}
}
