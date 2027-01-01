package extsubmit

import (
	"slices"
	"strings"

	"github.com/hanshuebner/herold/internal/auth/sendpolicy"
)

// CheckRelayFrom reports whether body, about to be relayed, names in From
// only addresses of accepted, those checked when the submission was
// accepted. A held submission reads the stored message at relay time, and
// that message can change in between. The returned Outcome ends a refused
// submission. An empty accepted list accepts body.
func CheckRelayFrom(body []byte, accepted []string) (Outcome, bool) {
	if len(accepted) == 0 {
		return Outcome{}, true
	}
	addrs, err := sendpolicy.FromAddresses(body)
	if err == nil && !slices.ContainsFunc(addrs, func(a string) bool {
		return !slices.ContainsFunc(accepted, func(b string) bool { return strings.EqualFold(a, b) })
	}) {
		return Outcome{}, true
	}
	return Outcome{
		State:      OutcomePermanent,
		Diagnostic: "not sent: the From header changed after the message was submitted",
	}, false
}
