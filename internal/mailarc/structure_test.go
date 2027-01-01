package mailarc_test

// RFC 8617 section 5.2 chain structure. Every signature in these chains is
// valid (sealed by interop_test.go's hand-written signer) unless the case
// says otherwise, so the structural defect alone decides the verdict.

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/mailarc"
	"github.com/hanshuebner/herold/internal/mailauth"
	"github.com/hanshuebner/herold/internal/mailauth/keymgmt"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite"
)

const structureBody = "hello\r\n"

// chainWithCVs seals one set per cv value, numbered from 1.
func chainWithCVs(t *testing.T, key *rsa.PrivateKey, cvs ...string) []arcHop {
	t.Helper()
	var hops []arcHop
	for i, cv := range cvs {
		hops = append(hops, sealByRFCWithCV(t, key, i+1, cv, "relaxed/relaxed", structureBody, interopFields, hops))
	}
	return hops
}

func assertFailReason(t *testing.T, v *mailarc.Verifier, msg, reason string) {
	t.Helper()
	r, err := v.Verify(context.Background(), strings.NewReader(msg))
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if r.Status != mailauth.AuthFail || !strings.Contains(r.Reason, reason) {
		t.Errorf("status = %v reason %q; want fail mentioning %q", r.Status, r.Reason, reason)
	}
}

func TestVerify_Structure_CVOfEverySeal(t *testing.T) {
	key, v := interopKey(t)
	for _, tc := range []struct {
		name, reason string
		cvs          []string
	}{
		{"pass_at_first", `i=1: cv="pass"`, []string{"pass"}},
		{"first_of_two_pass", `i=1: cv="pass"`, []string{"pass", "pass"}},
		{"middle_none", `i=2: cv="none"`, []string{"none", "none", "pass"}},
		{"earlier_fail", "cv=fail", []string{"none", "fail", "pass"}},
		{"first_fail", "cv=fail", []string{"fail", "pass"}},
		{"last_fail", "cv=fail", []string{"none", "fail"}},
		{"unknown", `i=1: cv="maybe"`, []string{"maybe", "pass"}},
		{"empty", `i=2: cv=""`, []string{"none", "", "pass"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := wireMessage(chainWithCVs(t, key, tc.cvs...), interopFields, structureBody)
			assertFailReason(t, v, msg, tc.reason)
		})
	}
}

// A second header of a kind for one instance fails the chain wherever it
// sits, whether or not the genuine one still verifies.
func TestVerify_Structure_Duplicates(t *testing.T) {
	key, v := interopKey(t)
	hops := chainWithCVs(t, key, "none", "pass")
	good := wireMessage(hops, interopFields, structureBody)
	assertStatus(t, v, good, mailauth.AuthPass)

	for _, tc := range []struct{ name, extra string }{
		{"aar", "ARC-Authentication-Results: i=1; mx.invalid; spf=pass"},
		{"aar_copy", hops[0].aar.wire},
		{"ams", "ARC-Message-Signature: i=1; a=rsa-sha256; d=example.com; s=s1; h=from; bh=AAAA; b=AAAA"},
		{"ams_newest", hops[1].ams.wire},
		{"seal", "ARC-Seal: i=1; a=rsa-sha256; cv=none; d=example.com; s=s1; b=AAAA"},
		{"seal_newest", hops[1].as.wire},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Above the genuine header and below it.
			assertFailReason(t, v, tc.extra+"\r\n"+good, "duplicate")
			assertFailReason(t, v, replaceOnce(t, good, "To: Bob", tc.extra+"\r\nTo: Bob"), "duplicate")
		})
	}
}

func TestVerify_Structure_Instances(t *testing.T) {
	key, v := interopKey(t)
	t.Run("not_from_one", func(t *testing.T) {
		hop := sealByRFCWithCV(t, key, 2, "pass", "relaxed/relaxed", structureBody, interopFields, nil)
		assertFailReason(t, v, wireMessage([]arcHop{hop}, interopFields, structureBody), "instance 1")
	})
	t.Run("gap", func(t *testing.T) {
		first := chainWithCVs(t, key, "none")
		third := sealByRFC(t, key, 3, "relaxed/relaxed", structureBody, interopFields, first)
		msg := wireMessage(append(first, third), interopFields, structureBody)
		assertFailReason(t, v, msg, "instance 2")
	})
	t.Run("missing_member", func(t *testing.T) {
		hops := chainWithCVs(t, key, "none", "pass")
		good := wireMessage(hops, interopFields, structureBody)
		for _, h := range []signedField{hops[0].aar, hops[0].ams, hops[0].as} {
			assertFailReason(t, v, replaceOnce(t, good, h.wire+"\r\n", ""), "incomplete set")
		}
	})
	t.Run("fifty_one", func(t *testing.T) {
		var b strings.Builder
		for i := 1; i <= mailarc.MaxChainLength+1; i++ {
			n := strconv.Itoa(i)
			b.WriteString("ARC-Seal: i=" + n + "; cv=pass\r\nARC-Message-Signature: i=" + n +
				"\r\nARC-Authentication-Results: i=" + n + "; mx\r\n")
		}
		b.WriteString("From: a@b\r\n\r\nhi\r\n")
		assertFailReason(t, v, b.String(), "exceeds max")
	})
}

// RFC 8617 section 5.1.2: the seal of a failed chain covers its own set
// only.
func TestSeal_FailedChainCoversOwnSet(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	st, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "store.db"), nil, clk)
	if err != nil {
		t.Fatalf("storesqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	log := slog.New(slog.DiscardHandler)
	km := keymgmt.NewManager(st.Meta(), log, clk, rand.Reader)
	if _, err := km.GenerateKey(ctx, "example.org", store.DKIMAlgorithmRSASHA256); err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	active, err := km.ActiveKey(ctx, "example.org")
	if err != nil {
		t.Fatalf("ActiveKey: %v", err)
	}
	signer, err := keymgmt.LoadPrivateKey(active)
	if err != nil {
		t.Fatalf("LoadPrivateKey: %v", err)
	}
	pub := signer.Public().(*rsa.PublicKey)

	incoming := buildChain(t, 1, generateRSAKeyForTest(t), store.DKIMAlgorithmRSASHA256, "example.com", "s1", []byte(baseMessage), nil)
	prior := mailauth.AuthResults{ARC: mailauth.ARCResult{Status: mailauth.AuthFail, Chain: 1}}
	sealed, err := mailarc.NewSealer(km, nil, log).Seal(ctx, incoming, prior, "example.org")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	// The new set is the topmost: AS, AMS, AAR.
	unfolded := strings.NewReplacer("\r\n\t", " ", "\r\n ", " ").Replace(string(sealed))
	lines := strings.SplitN(unfolded, "\r\n", 4)
	relaxed := func(line string) string {
		name, value, _ := strings.Cut(line, ": ")
		return strings.ToLower(name) + ":" + strings.Join(strings.Fields(value), " ")
	}
	skeleton, sigB64, ok := strings.Cut(relaxed(lines[0]), " b=")
	if !ok || !strings.Contains(skeleton, "i=2;") || !strings.Contains(skeleton, "cv=fail;") {
		t.Fatalf("unexpected seal %q", lines[0])
	}
	sig, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(sigB64, " ", ""))
	if err != nil {
		t.Fatalf("decode b=: %v", err)
	}
	input := relaxed(lines[2]) + "\r\n" + relaxed(lines[1]) + "\r\n" + skeleton + " b="
	d := sha256.Sum256([]byte(input))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, d[:], sig); err != nil {
		t.Errorf("cv=fail seal does not cover exactly its own set: %v", err)
	}
}
