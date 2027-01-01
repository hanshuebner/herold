package protosmtp

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/hanshuebner/herold/internal/maillist"
	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/store"
)

// ListPost is one post to a hosted list that reaches the server outside
// an SMTP session: a queued message for the list's posting address.
type ListPost struct {
	List     store.MailingList
	Raw      []byte
	MailFrom string
	// AuthenticatedLocal and SubmitterID are the queue row's: an
	// authenticated principal submitted the message, or the server
	// composed it.
	AuthenticatedLocal bool
	SubmitterID        store.PrincipalID
	// IdempotencyPrefix keys the fan-out copies across retries.
	IdempotencyPrefix string
}

// PostToList runs the list expander for post with the identity rules of
// SMTP submission (REQ-MLIST-13, REQ-MLIST-80): the authenticated
// principal is the poster, which for a submission from a sub-account is
// its parent. Relayed bytes are verified by their own
// DKIM/DMARC/ARC; SPF is skipped, as no sending host is known.
func (s *Server) PostToList(ctx context.Context, post ListPost) (maillist.ExpandResult, error) {
	if s.mlistExpander == nil {
		return maillist.ExpandResult{}, errors.New("protosmtp.PostToList: no mailing-list expander")
	}
	msg, err := mailparse.Parse(bytes.NewReader(post.Raw), mailparse.NewParseOptions())
	if err != nil {
		return maillist.ExpandResult{}, fmt.Errorf("protosmtp.PostToList: parse: %w", err)
	}
	in := maillist.ExpandInput{
		List:                     post.List,
		Parsed:                   msg,
		Raw:                      post.Raw,
		DeploymentMaxMessageSize: s.opts.MaxMessageSize,
		IdempotencyPrefix:        post.IdempotencyPrefix,
	}
	if !post.AuthenticatedLocal {
		in.Auth = s.ingestMailAuth(ctx, IngestRequest{Body: post.Raw, MailFrom: post.MailFrom})
	} else if post.SubmitterID != 0 {
		// A sub-account has no credentials, and its address is whatever
		// the identity it was separated from names; the parent is who
		// authenticated.
		p, err := s.store.Meta().GetPrincipalByID(ctx, post.SubmitterID)
		switch {
		case err == nil:
			poster := p.ID
			if p.IsSubAccount() {
				poster = p.ParentPrincipalID
			}
			in.SubmissionPrincipalID = &poster
		case !errors.Is(err, store.ErrNotFound):
			return maillist.ExpandResult{}, fmt.Errorf("protosmtp.PostToList: submitter: %w", err)
		}
	}
	return s.mlistExpander.Expand(ctx, in)
}
