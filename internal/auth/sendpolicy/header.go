package sendpolicy

// The From header rule of REQ-FLOW-41, shared by all three send
// surfaces: a message carries exactly one From field and the sender owns
// every address in it.

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/hanshuebner/herold/internal/mailparse"
)

// maxHeaderBytes bounds the header block ReadHeaderBlock collects.
const maxHeaderBytes = 1 << 20

// HeaderError reports a message whose header does not name its authors in
// one readable From field. The text is fit for the client.
type HeaderError struct{ Reason string }

func (e *HeaderError) Error() string { return e.Reason }

var (
	errHeaderBareCR     = &HeaderError{"message header contains a bare CR"}
	errHeaderUnreadable = &HeaderError{"message header cannot be read"}
	errHeaderTooLarge   = &HeaderError{"message header is too large"}
	errFromCount        = &HeaderError{"message needs exactly one From header field"}
	errFromUnreadable   = &HeaderError{"From header names no address that can be read"}
)

// ReadHeaderBlock reads r up to and including the empty line that ends
// the message header, so a caller can check a stored message without
// reading its body. A header beyond 1 MiB is a *HeaderError.
func ReadHeaderBlock(r io.Reader) ([]byte, error) {
	br := bufio.NewReader(io.LimitReader(r, maxHeaderBytes+1))
	var block []byte
	for {
		line, err := br.ReadBytes('\n')
		block = append(block, line...)
		if len(block) > maxHeaderBytes {
			return nil, errHeaderTooLarge
		}
		if errors.Is(err, io.EOF) {
			return block, nil
		}
		if err != nil {
			return nil, fmt.Errorf("sendpolicy: read message header: %w", err)
		}
		if len(line) == 1 || (len(line) == 2 && line[0] == '\r') {
			return block, nil
		}
	}
}

// FromAddresses returns every address of the message's From field, groups
// flattened to their members. raw is the message or its header block. A
// header without exactly one readable From field is a *HeaderError.
func FromAddresses(raw []byte) ([]string, error) {
	// A receiver that takes a bare CR for a line end would read header
	// fields this check does not see.
	if headerHasBareCR(raw) {
		return nil, errHeaderBareCR
	}
	// A header block that ends without its empty line gets one.
	msg, err := mailparse.ParseHeadersOnly(raw)
	if err != nil {
		msg, err = mailparse.ParseHeadersOnly(append(bytes.Clone(raw), "\r\n\r\n"...))
	}
	if err != nil {
		return nil, errHeaderUnreadable
	}
	var fields []string
	for _, key := range msg.Headers.Keys() {
		// net/textproto keeps "From :" under its own key.
		if strings.EqualFold(strings.TrimSpace(key), "From") {
			fields = append(fields, msg.Headers.GetAll(key)...)
		}
	}
	if len(fields) != 1 {
		return nil, errFromCount
	}
	parsed, err := mailparse.ParseAddressListHeader(fields[0])
	if err != nil || len(parsed) == 0 {
		return nil, errFromUnreadable
	}
	addrs := make([]string, len(parsed))
	for i, a := range parsed {
		addrs[i] = a.Address
	}
	return addrs, nil
}

// OwnerFunc decides whether the sender of one surface may use addr, a
// lower-cased addr-spec.
type OwnerFunc func(ctx context.Context, addr string) (Decision, error)

// Refusal names the first From address the sender may not use.
type Refusal struct {
	Address string
	Reason  Reason
}

// CheckHeaderFrom applies the From header rule to raw, the message or its
// header block. A nil Refusal and nil error accept the message. A
// *HeaderError refuses its header shape; any other error comes from owns
// and leaves the message undecided.
func CheckHeaderFrom(ctx context.Context, raw []byte, owns OwnerFunc) (*Refusal, error) {
	addrs, err := FromAddresses(raw)
	if err != nil {
		return nil, err
	}
	for _, a := range addrs {
		dec, err := owns(ctx, strings.ToLower(a))
		if err != nil {
			return nil, err
		}
		if !dec.Allowed {
			return &Refusal{Address: a, Reason: dec.Reason}, nil
		}
	}
	return nil, nil
}

// headerHasBareCR reports whether a header line of raw holds a CR that
// is not part of its line ending.
func headerHasBareCR(raw []byte) bool {
	for len(raw) > 0 {
		line, rest, _ := bytes.Cut(raw, []byte{'\n'})
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 {
			return false
		}
		if bytes.IndexByte(line, '\r') >= 0 {
			return true
		}
		raw = rest
	}
	return false
}
