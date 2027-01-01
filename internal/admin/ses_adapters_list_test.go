package admin

import (
	"context"
	"testing"

	"github.com/hanshuebner/herold/internal/maillist"
	"github.com/hanshuebner/herold/internal/protosmtp"
	"github.com/hanshuebner/herold/internal/sesinbound"
	"github.com/hanshuebner/herold/internal/store"
)

type sesListStub struct {
	posts    []store.MailingListID
	ingested int
}

func (s *sesListStub) IngestBytes(context.Context, protosmtp.IngestRequest) error {
	s.ingested++
	return nil
}

func (s *sesListStub) PostToList(_ context.Context, p protosmtp.ListPost) (maillist.ExpandResult, error) {
	s.posts = append(s.posts, p.List.ID)
	return maillist.ExpandResult{}, nil
}

// SES inbound mail for a posting address or an alias of a list goes to
// the list expander.
func TestSESInboundPostsToList(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal)
		for _, rcpt := range []string{ml.PostingAddress, h.aliasToList(t, "staff", ml)} {
			stub := &sesListStub{}
			a := &sesPipelineAdapter{smtp: stub, meta: h.st.Meta()}
			if err := a.Ingest(context.Background(), sesinbound.IngestMsg{
				Body: []byte(h.message(rcpt, "ses")), MailFrom: "poster@example.org", EnvelopeTo: []string{rcpt},
			}); err != nil {
				t.Fatalf("Ingest(%s): %v", rcpt, err)
			}
			if len(stub.posts) != 1 || stub.posts[0] != ml.ID || stub.ingested != 0 {
				t.Errorf("%s: posts %v, ingested %d, want one post to the list", rcpt, stub.posts, stub.ingested)
			}
		}
	})
}
