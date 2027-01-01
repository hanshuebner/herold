package store

import "strings"

// NormalizeEnvelopeAddress returns the form in which a queue row holds an
// SMTP reverse-path or forward-path: trimmed, with the domain in lower
// case. The local-part is case sensitive (RFC 5321 section 2.4) and is
// kept as given. The empty null reverse-path stays empty.
func NormalizeEnvelopeAddress(addr string) string {
	addr = strings.TrimSpace(addr)
	at := strings.LastIndexByte(addr, '@')
	if at < 0 {
		return addr
	}
	return addr[:at] + strings.ToLower(addr[at:])
}
