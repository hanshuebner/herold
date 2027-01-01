package protosmtp_test

import "testing"

// RecipientRejected marks permanent replies of the recipient's MX to the
// recipient or the message, and no refusal of the session or the sender.
func TestDeliver_RecipientRejected(t *testing.T) {
	for name, c := range map[string]struct {
		script addrScript
		want   bool
	}{
		"greeting":   {addrScript{greeting: "554 5.3.2 go away"}, false},
		"mail_from":  {addrScript{mail: "550 5.7.1 sender refused"}, false},
		"rcpt":       {addrScript{rcpt: "550 5.1.1 no such user"}, true},
		"data_final": {addrScript{final: "554 5.7.1 refused"}, true},
		"rcpt_4xx":   {addrScript{rcpt: "450 4.2.0 later"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			env := orderedEnv(t, []string{v4a}, map[string]addrScript{a25(v4a): c.script})
			if out := env.deliver(t); out.RecipientRejected != c.want {
				t.Fatalf("RecipientRejected = %v, want %v (%d %s)", out.RecipientRejected, c.want, out.SMTPCode, out.Diagnostic)
			}
		})
	}
}
