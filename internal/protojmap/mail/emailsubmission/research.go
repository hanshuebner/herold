package emailsubmission

import (
	"bytes"
	"net/mail"

	"github.com/hanshuebner/herold/internal/mailparse"
)

// messageIDOf returns the normalised Message-ID of a raw message, or "".
func messageIDOf(body []byte) string {
	m, err := mail.ReadMessage(bytes.NewReader(body))
	if err != nil {
		return ""
	}
	return mailparse.NormalizeMessageID(m.Header.Get("Message-ID"))
}
