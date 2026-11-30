package mailparse

import "testing"

func TestDecodeBody(t *testing.T) {
	cases := []struct {
		name, in, cte, charset, want string
	}{
		{"identity", "plain", "", "", "plain"},
		{"identity 7bit", "plain", "7bit", "us-ascii", "plain"},
		{"base64 wrapped", "SGVs\r\nbG8=\r\n", "Base64", "utf-8", "Hello"},
		{"qp latin1", "Caf=E9 =\r\nx", "quoted-printable", "iso-8859-1", "Café x"},
		{"base64 latin1", "Q2Fm6Q==", "base64", "windows-1252", "Café"},
		{"unknown charset passes through", "abc", "", "x-no-such", "abc"},
		{"malformed base64 lenient", "SGVsbG8!!", "base64", "", "Hello"},
	}
	for _, c := range cases {
		if got := string(DecodeBody([]byte(c.in), c.cte, c.charset)); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}
