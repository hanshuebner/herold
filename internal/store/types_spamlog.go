package store

import "time"

// The spam log (REQ-FILT-150..156) keeps one record per classified
// message for the administrator's statistics and log. A record is
// independent of the messages table, so deleting a message leaves it in
// place and a message refused at SMTP time has one too.

// SpamOutcome says what happened to a classified message.
type SpamOutcome string

const (
	// SpamOutcomeRefused: answered with a 5xx at DATA as spam.
	SpamOutcomeRefused SpamOutcome = "refused"
	// SpamOutcomeJunk: filed into a Junk mailbox for a recipient.
	SpamOutcomeJunk SpamOutcome = "junk"
	// SpamOutcomeDelivered: delivered outside Junk (a mailbox, a mailing
	// list, or a webhook recipient) with a verdict other than spam.
	SpamOutcomeDelivered SpamOutcome = "delivered"
	// SpamOutcomeDeliveredSpam: delivered outside Junk although the
	// verdict was spam. The row stores SpamOutcomeDelivered next to the
	// spam verdict; reads report this outcome.
	SpamOutcomeDeliveredSpam SpamOutcome = "delivered_spam"
	// SpamOutcomeForwarded: relayed to an address, with no local copy.
	SpamOutcomeForwarded SpamOutcome = "forwarded"
	// SpamOutcomeDiscarded: accepted and neither delivered nor relayed
	// (Sieve discard or reject, attachment policy bounce).
	SpamOutcomeDiscarded SpamOutcome = "discarded"
	// SpamOutcomeNotClassified: the classifier call failed; the message
	// was handled as unclassified.
	SpamOutcomeNotClassified SpamOutcome = "not_classified"
)

// SpamOutcomes lists every outcome.
var SpamOutcomes = []SpamOutcome{
	SpamOutcomeRefused, SpamOutcomeJunk, SpamOutcomeDelivered, SpamOutcomeDeliveredSpam,
	SpamOutcomeForwarded, SpamOutcomeDiscarded, SpamOutcomeNotClassified,
}

// SpamDeliveryCause says why a message with a spam verdict was delivered
// outside Junk, when no never-spam rule (SpamLogEntry.DeliveryOverride)
// did it.
type SpamDeliveryCause string

const (
	// SpamCauseMailingList: the recipient is a hosted mailing list.
	SpamCauseMailingList SpamDeliveryCause = "mailing_list"
	// SpamCauseWebhook: the recipient is a webhook.
	SpamCauseWebhook SpamDeliveryCause = "webhook"
	// SpamCauseFilter: the recipient's own filter filed the message.
	SpamCauseFilter SpamDeliveryCause = "filter"
)

// SpamLogReceived reports whether a record of source stands for received
// mail, which is what the spam log covers (REQ-FILT-150). "submission" is
// mail a user sends. "loopback" is the queue's local delivery: mail users
// send each other, and the copies made of an arriving message by a mailing
// list, a redirect or a forward, whose arrival has its own record.
func SpamLogReceived(source string) bool {
	return source != "submission" && source != "loopback"
}

// SpamVerdictSpam is the verdict string that counts a record as spam in
// the top-sender, top-recipient and score figures.
const SpamVerdictSpam = "spam"

// SpamLogEntry is one record of the spam log.
type SpamLogEntry struct {
	ID int64
	At time.Time
	// Source is the path the message arrived on: "smtp", "ses_inbound",
	// "ingest", or "imap-import". Rows of other sources (SpamLogReceived)
	// are left out of every read.
	Source string
	// Verdict is the classifier's verdict: "ham", "suspect", "spam", or
	// "unclassified".
	Verdict string
	// Score is nil when the classifier produced none.
	Score   *float64
	Outcome SpamOutcome
	// Reason is the classifier's explanation, or the failure class and
	// detail of an unclassified message.
	Reason string
	// DeliveryOverride names the filter that kept a spam verdict out of
	// Junk; empty otherwise.
	DeliveryOverride string
	// DeliveryCause is set with SpamOutcomeDeliveredSpam when no rule
	// is named and the cause is known.
	DeliveryCause SpamDeliveryCause
	// Sender is the From header address (envelope sender when the header
	// has none), lower-cased.
	Sender       string
	SenderDomain string
	Subject      string
	MessageID    string
	// Recipients are the envelope recipient addresses, lower-cased.
	Recipients []string
}

// SpamLogFilter selects records of the spam log, newest first.
type SpamLogFilter struct {
	// Domains restricts to records with a recipient in one of these
	// domains, and restricts the returned Recipients to those domains.
	// nil is unrestricted; non-nil empty matches nothing.
	Domains      []string
	Outcome      SpamOutcome
	Verdict      string
	SenderDomain string
	// Recipient is a full address, or "@domain".
	Recipient string
	// Since, when non-zero, is the inclusive lower time bound.
	Since time.Time
	// BeforeAt and BeforeID are the keyset cursor: only records ordered
	// after (older than) that pair are returned. Zero BeforeAt starts at
	// the newest.
	BeforeAt time.Time
	BeforeID int64
	Limit    int
}

// SpamStatsBucket is the width of the time buckets SpamLogStats counts
// in. Every time zone offset is a multiple of it, so a caller can add
// buckets up into calendar days of any zone.
const SpamStatsBucket = 15 * time.Minute

// SpamStatsFilter selects the records SpamLogStats aggregates.
type SpamStatsFilter struct {
	Since time.Time
	// Domains has the meaning of SpamLogFilter.Domains.
	Domains []string
	// Top bounds the sender-domain and recipient lists.
	Top int
}

// SpamStats is the aggregate over the selected records.
type SpamStats struct {
	// Oldest is the time of the oldest record visible under
	// SpamStatsFilter.Domains, whatever Since says; zero without one.
	Oldest time.Time
	// Buckets counts records per time bucket and outcome.
	Buckets []SpamBucketCount
	// TopSenderDomains and TopRecipients count records with a spam
	// verdict, most frequent first.
	TopSenderDomains []SpamNameCount
	TopRecipients    []SpamNameCount
	// Scores counts records with a spam verdict by score, in hundredths.
	Scores []SpamScoreCount
}

// SpamBucketCount is the number of records with Outcome in the bucket
// starting at Start.
type SpamBucketCount struct {
	Start   time.Time
	Outcome SpamOutcome
	Count   int
}

// SpamNameCount counts records for one sender domain or recipient.
type SpamNameCount struct {
	Name  string
	Count int
}

// SpamScoreCount counts records whose score, rounded down to a
// hundredth, is Hundredths/100.
type SpamScoreCount struct {
	Hundredths int
	Count      int
}
