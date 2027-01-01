package admin

// Posts to hosted lists over SES inbound (re #645): the real handler,
// adapter, queue and list expander, with SNS and S3 stood in for.

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // SNS v1 uses SHA-1.
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-msgauth/dkim"

	"github.com/hanshuebner/herold/internal/mailauth"
	"github.com/hanshuebner/herold/internal/sesinbound"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testharness/fakedns"
)

const sesPoster = "poster@example.org"

// sesDNS answers the DKIM key lookup of the poster's domain.
type sesDNS struct{ d *fakedns.Resolver }

func (a sesDNS) TXTLookup(ctx context.Context, name string) ([]string, error) {
	out, err := a.d.LookupTXT(ctx, name)
	if errors.Is(err, fakedns.ErrNoRecords) {
		return nil, fmt.Errorf("%w: %s", mailauth.ErrNoRecords, name)
	}
	return out, err
}

func (a sesDNS) MXLookup(_ context.Context, name string) ([]*net.MX, error) {
	return nil, fmt.Errorf("%w: %s", mailauth.ErrNoRecords, name)
}

func (a sesDNS) IPLookup(_ context.Context, name string) ([]net.IP, error) {
	return nil, fmt.Errorf("%w: %s", mailauth.ErrNoRecords, name)
}

type sesHarness struct {
	*listPostHarness
	dkimKey *rsa.PrivateKey
	snsKey  *rsa.PrivateKey
	certURL string

	mu      sync.Mutex
	handler http.Handler
	objects map[string][]byte
}

// startSESServer starts a list server with SES inbound enabled.
func startSESServer(t *testing.T, backend string) *sesHarness {
	t.Helper()
	t.Setenv("HEROLD_TEST_AWS_KEY", "AKIAIOSFODNN7EXAMPLE")
	t.Setenv("HEROLD_TEST_AWS_SECRET", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")
	s := &sesHarness{objects: map[string][]byte{}}
	var err error
	if s.dkimKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if s.snsKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pub, err := x509.MarshalPKIXPublicKey(&s.dkimKey.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	dns := fakedns.New()
	dns.AddTXT("sel._domainkey.example.org", "v=DKIM1; k=rsa; p="+base64.StdEncoding.EncodeToString(pub))

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "sns"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &s.snsKey.PublicKey, s.snsKey)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	certSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	}))
	t.Cleanup(certSrv.Close)
	s.certURL = certSrv.URL + "/cert.pem"
	s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		_, _ = w.Write(s.objects[strings.TrimPrefix(r.URL.Path, "/bucket/")])
	}))
	t.Cleanup(s3Srv.Close)

	extra := "[hooks.ses_inbound]\nenabled = true\naws_region = \"us-east-1\"\n" +
		"s3_bucket_allowlist = [\"bucket\"]\nsns_topic_arn_allowlist = [\"arn:topic\"]\n" +
		"signature_cert_host_allowlist = [\"127.0.0.1\"]\n" +
		"aws_access_key_id_env = \"$HEROLD_TEST_AWS_KEY\"\naws_secret_access_key_env = \"$HEROLD_TEST_AWS_SECRET\"\n"
	s.listPostHarness = startListPostServerWith(t, backend, extra, func(o *StartOpts) {
		o.Resolver = sesDNS{d: dns}
		o.SESHandler = func(cfg sesinbound.Config, p sesinbound.Pipeline, seen sesinbound.SeenStore, audit sesinbound.AuditLogger) http.Handler {
			h := sesinbound.NewForTest(cfg, p, seen, audit, s3Srv.URL)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.handler = h
			return h
		}
	})
	return s
}

// signed returns a post from sesPoster to rcpt, DKIM-signed by its domain.
func (s *sesHarness) signed(t *testing.T, rcpt, id string) []byte {
	t.Helper()
	msg := "From: " + sesPoster + "\r\nTo: " + rcpt + "\r\nSubject: over ses\r\n" +
		"Message-ID: <" + id + "@example.org>\r\n\r\nbody " + id + "\r\n"
	var out bytes.Buffer
	if err := dkim.Sign(&out, strings.NewReader(msg), &dkim.SignOptions{
		Domain: "example.org", Selector: "sel", Signer: s.dkimKey, Hash: crypto.SHA256,
		HeaderKeys: []string{"From", "To", "Subject", "Message-ID"},
	}); err != nil {
		t.Fatalf("dkim.Sign: %v", err)
	}
	return out.Bytes()
}

// notify posts the SNS notification id for a stored message to the webhook
// and returns the status.
func (s *sesHarness) notify(t *testing.T, id string, raw []byte, rcpts ...string) int {
	t.Helper()
	s.mu.Lock()
	s.objects[id] = raw
	s.mu.Unlock()
	inner, _ := json.Marshal(map[string]any{
		"mail": map[string]any{"source": sesPoster, "destination": rcpts, "messageId": id},
		"receipt": map[string]any{"action": map[string]any{
			"type": "S3", "bucketName": "bucket", "objectKey": id,
		}},
	})
	m := map[string]string{
		"Type": "Notification", "MessageId": id, "TopicArn": "arn:topic", "Message": string(inner),
		"Timestamp": "2027-01-01T00:00:00.000Z", "SignatureVersion": "1", "SigningCertURL": s.certURL,
	}
	signing := ""
	for _, k := range []string{"Message", "MessageId", "Timestamp", "TopicArn", "Type"} {
		signing += k + "\n" + m[k] + "\n"
	}
	sum := sha1.Sum([]byte(signing)) //nolint:gosec // SNS v1.
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.snsKey, crypto.SHA1, sum[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	m["Signature"] = base64.StdEncoding.EncodeToString(sig)
	body, _ := json.Marshal(m)
	resp, err := http.Post("http://"+s.publicAddr+"/hooks/ses/inbound", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post notification: %v", err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// waitFor polls until cond holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// failInsert makes every insert into table that matches when fail, and
// returns the function that ends this.
func (s *sesHarness) failInsert(t *testing.T, backend, table, when string) func() {
	t.Helper()
	var drop []string
	if backend == "postgres" {
		drop = []string{"DROP TRIGGER IF EXISTS test_fail ON " + table, "DROP FUNCTION IF EXISTS test_fail()"}
		s.execSQL(t, "CREATE FUNCTION test_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'test failure'; END $$")
		s.execSQL(t, "CREATE TRIGGER test_fail BEFORE INSERT ON "+table+" FOR EACH ROW WHEN ("+when+") EXECUTE FUNCTION test_fail()")
	} else {
		drop = []string{"DROP TRIGGER IF EXISTS test_fail"}
		s.execSQL(t, "CREATE TRIGGER test_fail BEFORE INSERT ON "+table+" WHEN "+when+" BEGIN SELECT RAISE(ABORT, 'test failure'); END")
	}
	var once sync.Once
	end := func() {
		once.Do(func() {
			for _, stmt := range drop {
				s.execSQL(t, stmt)
			}
		})
	}
	t.Cleanup(end)
	return end
}

// A signed post from a member reaches the external and local members of a
// members-only list, also through an alias; an unsigned one does not.
func TestSESListPost_Delivered(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		s := startSESServer(t, backend)
		ml := s.addList(t, "news", s.bob, store.MailingListPostingMembersOnly,
			listPostExternal, s.addr("bob"), sesPoster)
		staff := s.aliasToList(t, "staff", ml)
		for i, rcpt := range []string{ml.PostingAddress, staff} {
			id := fmt.Sprintf("signed-%d", i)
			if code := s.notify(t, id, s.signed(t, rcpt, id), rcpt); code != http.StatusOK {
				t.Fatalf("status = %d, want 200", code)
			}
			waitFor(t, "the external member's copy", func() bool { return len(s.sinkCopies(listPostExternal)) == i+1 })
		}
		s.settle(t)
		s.wantCopies(t, map[string]int{listPostExternal: 2, sesPoster: 2})
		c := s.sinkCopies(listPostExternal)[0]
		if !strings.HasPrefix(c.from, "news+bounce-") || !strings.Contains(c.data, "List-Post: <mailto:"+ml.PostingAddress+">") {
			t.Errorf("copy: from %q, want the list's return path and headers", c.from)
		}
		if n := len(s.mail(t, s.bob)); n != 2 {
			t.Errorf("local member messages = %d, want 2", n)
		}
		if n := len(s.mail(t, ml.PrincipalID)); n != 0 {
			t.Errorf("group principal messages = %d, want 0", n)
		}

		forged := "From: " + sesPoster + "\r\nTo: " + ml.PostingAddress + "\r\nSubject: forged\r\nMessage-ID: <f@example.org>\r\n\r\nx\r\n"
		s.notify(t, "forged", []byte(forged), ml.PostingAddress)
		rows := s.settle(t)
		s.wantCopies(t, map[string]int{listPostExternal: 2, sesPoster: 2})
		for _, r := range rows {
			if r.MailFrom == "" {
				t.Errorf("failure notice queued: %+v", r)
			}
		}
	})
}

// The expansion of a list fails halfway: the account recipient has the
// message, and the retried delivery completes the list without a second
// copy for anyone.
func TestSESListPost_ExpansionRetried(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		s := startSESServer(t, backend)
		inner := s.addList(t, "dev", s.bob, store.MailingListPostingModerated, nestedExternal)
		outer := s.addList(t, "news", s.bob, store.MailingListPostingOpen, listPostExternal, inner.PostingAddress)
		repair := s.failInsert(t, backend, "mailing_list_held_post", "1=1")
		raw := s.signed(t, outer.PostingAddress, "halfway")
		if code := s.notify(t, "halfway", raw, outer.PostingAddress, s.addr("alice")); code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		var row store.QueueItem
		waitFor(t, "a deferred delivery of the post", func() bool {
			rows, err := s.st.Meta().ListQueueItems(context.Background(), store.QueueFilter{})
			if err != nil {
				t.Fatalf("ListQueueItems: %v", err)
			}
			for _, r := range rows {
				if r.RcptTo == outer.PostingAddress && r.State == store.QueueStateDeferred {
					row = r
					return true
				}
			}
			return false
		})
		if n := len(s.mail(t, s.pid)); n != 1 {
			t.Errorf("account messages = %d, want 1", n)
		}
		repair()
		ctx := context.Background()
		if err := s.st.Meta().HoldQueueItem(ctx, row.ID); err != nil {
			t.Fatalf("HoldQueueItem: %v", err)
		}
		if err := s.st.Meta().ReleaseQueueItem(ctx, row.ID); err != nil {
			t.Fatalf("ReleaseQueueItem: %v", err)
		}
		s.settle(t)
		s.approve(t, inner)
		s.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 1})
		if n := len(s.mail(t, s.pid)); n != 1 {
			t.Errorf("account messages = %d, want 1", n)
		}
	})
}

// One of two lists cannot be queued: the webhook answers 503, and the notification
// delivered again completes that list; the account recipient and the other
// list's member have one copy, and the account's Sieve script runs once.
func TestSESListPost_HandOffRetried(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		s := startSESServer(t, backend)
		ml := s.addList(t, "news", s.bob, store.MailingListPostingOpen, listPostExternal)
		other := s.addList(t, "other", s.bob, store.MailingListPostingOpen, nestedExternal)
		repair := s.failInsert(t, backend, "queue", "NEW.rcpt_to = '"+ml.PostingAddress+"'")
		raw := s.signed(t, ml.PostingAddress, "handoff")
		const redirected = "redirected@example.net"
		if err := s.st.Meta().SetSieveScript(context.Background(), s.pid,
			`redirect "`+redirected+`"; keep;`); err != nil {
			t.Fatalf("SetSieveScript: %v", err)
		}
		rcpts := []string{other.PostingAddress, ml.PostingAddress, s.addr("alice")}
		for range 2 {
			if code := s.notify(t, "handoff", raw, rcpts...); code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503", code)
			}
		}
		if n := len(s.mail(t, s.pid)); n != 1 {
			t.Errorf("account messages = %d, want 1", n)
		}
		repair()
		for range 2 {
			if code := s.notify(t, "handoff", raw, rcpts...); code != http.StatusOK {
				t.Fatalf("status = %d, want 200", code)
			}
		}
		s.settle(t)
		s.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 1, redirected: 1})
		if n := len(s.mail(t, s.pid)); n != 1 {
			t.Errorf("account messages = %d, want 1", n)
		}
	})
}
