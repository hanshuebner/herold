package mailarc_test

// The chains in this file are sealed by the test itself: every canonical
// form is written out by hand and signed per RFC 6376 section 3.7 and RFC
// 8617 section 5.1.1, so the verifier is checked against the specification
// and not against this package's own sealer.

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/mailarc"
	"github.com/hanshuebner/herold/internal/mailauth"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testharness/fakedns"
)

// signedField is one message header as it appears on the wire and in its
// relaxed canonical form.
type signedField struct{ wire, relaxed string }

// interopFields are listed in h= order.
var interopFields = []signedField{
	{"To: Bob <bob@example.net>", "to:Bob <bob@example.net>"},
	{"Subject:   folded\r\n\tsubject  line ", "subject:folded subject line"},
	{"Message-ID: <abc@example.com>", "message-id:<abc@example.com>"},
	{"Date: Fri, 24 Apr 2026 12:00:00 +0000", "date:Fri, 24 Apr 2026 12:00:00 +0000"},
	{"From: Alice <alice@example.com>", "from:Alice <alice@example.com>"},
	{"MIME-Version: 1.0", "mime-version:1.0"},
	{"DKIM-Signature: v=1; a=rsa-sha256; d=example.com;\r\n        s=s0; h=from; bh=AAAA;\r\n        b=BBBB",
		"dkim-signature:v=1; a=rsa-sha256; d=example.com; s=s0; h=from; bh=AAAA; b=BBBB"},
}

const interopHList = "to:subject:message-id:date:from:mime-version:dkim-signature"

// interopBody carries trailing whitespace, a whitespace run and trailing
// blank lines, so the two body canonicalisations differ.
const (
	interopBody        = "hello   world \r\nsecond\tline\r\n\r\n\r\n"
	interopBodyRelaxed = "hello world\r\nsecond line\r\n"
	interopBodySimple  = "hello   world \r\nsecond\tline\r\n"
)

func rfcSign(t *testing.T, key *rsa.PrivateKey, input string) string {
	t.Helper()
	d := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return base64.StdEncoding.EncodeToString(sig)
}

func bodyHashB64(canonical string) string {
	d := sha256.Sum256([]byte(canonical))
	return base64.StdEncoding.EncodeToString(d[:])
}

// arcHop is one sealed set: wire headers and relaxed canonical forms.
type arcHop struct{ aar, ams, as signedField }

// sealByRFC builds set i over fields and the canonical body, on top of the
// prior sets. cTag is the AMS c= tag ("" omits it). The AMS carries a
// darn= tag after b=, as Gmail's does.
func sealByRFC(t *testing.T, key *rsa.PrivateKey, i int, cTag, canonBody string, fields []signedField, prior []arcHop) arcHop {
	t.Helper()
	cv := "none"
	if i > 1 {
		cv = "pass"
	}
	return sealByRFCWithCV(t, key, i, cv, cTag, canonBody, fields, prior)
}

// sealByRFCWithCV is sealByRFC with the seal's cv= value chosen by the test.
func sealByRFCWithCV(t *testing.T, key *rsa.PrivateKey, i int, cv, cTag, canonBody string, fields []signedField, prior []arcHop) arcHop {
	t.Helper()
	inst := strconv.Itoa(i)
	headerCanon, _, _ := strings.Cut(cTag, "/")

	var input strings.Builder
	for _, f := range fields {
		if headerCanon == "relaxed" {
			input.WriteString(f.relaxed + "\r\n")
		} else {
			input.WriteString(f.wire + "\r\n")
		}
	}
	cWire := ""
	if cTag != "" {
		cWire = " c=" + cTag + ";"
	}
	bh := bodyHashB64(canonBody)
	wireHead := "ARC-Message-Signature: i=" + inst + "; a=rsa-sha256;" + cWire +
		" d=example.com; s=s1;\r\n        h=" + interopHList + ";\r\n        bh=" + bh + ";\r\n        b="
	wireTail := ";\r\n        darn=example.net"
	relaxedHead := "arc-message-signature:i=" + inst + "; a=rsa-sha256;" + cWire +
		" d=example.com; s=s1; h=" + interopHList + "; bh=" + bh + "; b="
	if headerCanon == "relaxed" {
		input.WriteString(relaxedHead + "; darn=example.net")
	} else {
		input.WriteString(wireHead + wireTail)
	}
	sig := rfcSign(t, key, input.String())

	var hop arcHop
	hop.ams = signedField{wireHead + sig + wireTail, relaxedHead + sig + "; darn=example.net"}
	hop.aar = signedField{
		"ARC-Authentication-Results: i=" + inst + "; mx.example.com;\r\n\tspf=pass",
		"arc-authentication-results:i=" + inst + "; mx.example.com; spf=pass",
	}
	var seal strings.Builder
	for _, p := range prior {
		seal.WriteString(p.aar.relaxed + "\r\n" + p.ams.relaxed + "\r\n" + p.as.relaxed + "\r\n")
	}
	seal.WriteString(hop.aar.relaxed + "\r\n" + hop.ams.relaxed + "\r\n")
	head := "i=" + inst + "; a=rsa-sha256; cv=" + cv + "; d=example.com; s=s1; b="
	seal.WriteString("arc-seal:" + head)
	sealSig := rfcSign(t, key, seal.String())
	hop.as = signedField{"ARC-Seal: " + head + sealSig, "arc-seal:" + head + sealSig}
	return hop
}

// wireMessage renders the hops (newest first), the fields and the body.
func wireMessage(hops []arcHop, fields []signedField, body string) string {
	var b strings.Builder
	for i := len(hops) - 1; i >= 0; i-- {
		b.WriteString(hops[i].as.wire + "\r\n" + hops[i].ams.wire + "\r\n" + hops[i].aar.wire + "\r\n")
	}
	for _, f := range fields {
		b.WriteString(f.wire + "\r\n")
	}
	b.WriteString("\r\n" + body)
	return b.String()
}

func interopKey(t *testing.T) (*rsa.PrivateKey, *mailarc.Verifier) {
	t.Helper()
	key := generateRSAKeyForTest(t)
	dns := fakedns.New()
	publishKey(t, dns, key, "example.com", "s1", "rsa")
	return key, newVerifierWithDNS(dns)
}

func assertStatus(t *testing.T, v *mailarc.Verifier, msg string, want mailauth.AuthStatus) {
	t.Helper()
	r, err := v.Verify(context.Background(), strings.NewReader(msg))
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if r.Status != want {
		t.Errorf("status = %v want %v (reason=%q)", r.Status, want, r.Reason)
	}
}

func replaceOnce(t *testing.T, s, old, new string) string {
	t.Helper()
	if !strings.Contains(s, old) {
		t.Fatalf("fixture lacks %q", old)
	}
	return strings.Replace(s, old, new, 1)
}

func TestVerify_Interop_Canonicalizations(t *testing.T) {
	key, v := interopKey(t)
	for _, tc := range []struct{ name, cTag, canonBody string }{
		{"relaxed_relaxed", "relaxed/relaxed", interopBodyRelaxed},
		{"relaxed_simple", "relaxed/simple", interopBodySimple},
		{"relaxed_only", "relaxed", interopBodySimple},
		{"simple_relaxed", "simple/relaxed", interopBodyRelaxed},
		{"simple_simple", "simple/simple", interopBodySimple},
		{"absent", "", interopBodySimple},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hop := sealByRFC(t, key, 1, tc.cTag, tc.canonBody, interopFields, nil)
			msg := wireMessage([]arcHop{hop}, interopFields, interopBody)
			assertStatus(t, v, msg, mailauth.AuthPass)
			assertStatus(t, v, replaceOnce(t, msg, "subject  line", "subject  lime"), mailauth.AuthFail)
			assertStatus(t, v, replaceOnce(t, msg, "second\tline", "second\tlime"), mailauth.AuthFail)
			assertStatus(t, v, replaceOnce(t, msg, "darn=example.net", "darn=example.org"), mailauth.AuthFail)
			assertStatus(t, v, replaceOnce(t, msg, "spf=pass", "spf=fail"), mailauth.AuthFail)
		})
	}
}

// Header and body octets outside UTF-8 are signed as they are.
func TestVerify_Interop_RawOctets(t *testing.T) {
	key, v := interopKey(t)
	fields := append([]signedField(nil), interopFields...)
	fields[1] = signedField{"Subject: caf\xe9  au lait\xa0", "subject:caf\xe9 au lait\xa0"}
	hop := sealByRFC(t, key, 1, "relaxed/relaxed", "gr\xfc\xdfe aus K\xf6ln\r\n", fields, nil)
	msg := wireMessage([]arcHop{hop}, fields, "gr\xfc\xdfe  aus K\xf6ln \r\n")
	assertStatus(t, v, msg, mailauth.AuthPass)
	assertStatus(t, v, replaceOnce(t, msg, "K\xf6ln", "K\xf7ln"), mailauth.AuthFail)
}

// RFC 8617 section 5.2: only the newest AMS has to match the message; an
// intermediary that rewrites the message leaves older ones stale.
func TestVerify_Interop_IntermediaryRewrite(t *testing.T) {
	key, v := interopKey(t)
	first := sealByRFC(t, key, 1, "relaxed/relaxed", "original\r\n", interopFields, nil)

	rewritten := append([]signedField(nil), interopFields...)
	rewritten[1] = signedField{"Subject: [list] hello", "subject:[list] hello"}
	second := sealByRFC(t, key, 2, "relaxed/relaxed", "original\r\nfooter\r\n", rewritten, []arcHop{first})

	msg := wireMessage([]arcHop{first, second}, rewritten, "original\r\nfooter\r\n")
	assertStatus(t, v, msg, mailauth.AuthPass)
	assertStatus(t, v, replaceOnce(t, msg, "footer", "foozle"), mailauth.AuthFail)
	// The older set stays covered by both seals.
	assertStatus(t, v, replaceOnce(t, msg, "i=1; mx.example.com;\r\n\tspf=pass", "i=1; mx.example.com;\r\n\tspf=fail"), mailauth.AuthFail)
}

// The sealer's AMS verifies against an RFC signing input built by hand.
func TestSealedAMS_MatchesRFCSigningInput(t *testing.T) {
	key := generateRSAKeyForTest(t)
	sealed := buildChain(t, 1, key, store.DKIMAlgorithmRSASHA256, "example.com", "s1", []byte(baseMessage), nil)

	header, _, _ := bytes.Cut(sealed, []byte("\r\n\r\n"))
	unfolded := strings.NewReplacer("\r\n\t", " ", "\r\n ", " ").Replace(string(header))
	var ams string
	for _, line := range strings.Split(unfolded, "\r\n") {
		if v, ok := strings.CutPrefix(line, "ARC-Message-Signature: "); ok {
			ams = v
		}
	}
	skeleton, sigB64, ok := strings.Cut(ams, " b=")
	if !ok {
		t.Fatalf("no b= in AMS %q", ams)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(sigB64, " ", ""))
	if err != nil {
		t.Fatalf("decode b=: %v", err)
	}
	input := "from:alice@example.com\r\n" +
		"to:bob@example.net\r\n" +
		"subject:hello\r\n" +
		"date:Fri, 24 Apr 2026 12:00:00 +0000\r\n" +
		"message-id:<abc@example.com>\r\n" +
		"arc-message-signature:" + skeleton + " b="
	d := sha256.Sum256([]byte(input))
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, d[:], sig); err != nil {
		t.Fatalf("AMS does not sign the RFC 6376 input: %v", err)
	}
}
