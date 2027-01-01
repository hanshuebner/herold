package store

import (
	"strings"
	"time"
)

// PrincipalID uniquely identifies a Principal within a Herold deployment.
// It is assigned by the metadata store on insert and never reused.
type PrincipalID uint64

// OIDCProviderID uniquely identifies a configured OIDC provider within a
// Herold deployment. The identity is the operator-chosen provider Name
// (stable across restarts, single string column in the schema); it is
// typed as its own alias so method signatures stay readable without a
// schema-level change to the existing oidc_providers table.
type OIDCProviderID string

// AuditLogID is the primary key of an audit-log entry. Monotonically
// increasing across the store; never reused after a row is deleted
// (in practice rows are only pruned by retention, never UPDATEd).
type AuditLogID uint64

// MailboxID uniquely identifies a Mailbox owned by a Principal. Stable
// for the life of the mailbox; not reused after the mailbox is deleted.
type MailboxID uint64

// MessageID uniquely identifies a message row (a specific placement of a
// blob into a mailbox). Distinct from the content-addressed BlobRef; one
// blob may be referenced by many MessageIDs (fanout / copy).
type MessageID uint64

// AliasID uniquely identifies an alias mapping.
type AliasID uint64

// APIKeyID uniquely identifies an API key.
type APIKeyID uint64

// OAuthAuthCodeID uniquely identifies an issued OAuth 2.0 authorization
// code row (issue #199, REQ-AND-AUTH-01/02).
type OAuthAuthCodeID uint64

// OAuthRefreshTokenID uniquely identifies an OAuth 2.0 refresh-token row
// (issue #199, REQ-AND-AUTH-01/02).
type OAuthRefreshTokenID uint64

// UID is an IMAP message UID, unique within a mailbox for the lifetime of
// its UIDVALIDITY epoch. 32-bit per RFC 3501.
type UID uint32

// ModSeq is the IMAP CONDSTORE/QRESYNC modification sequence per mailbox,
// strictly increasing (RFC 7162). Also used as the per-mailbox monotonic
// version counter in our metadata store.
type ModSeq uint64

// UIDValidity is the IMAP UIDVALIDITY value for a mailbox (RFC 3501). It
// is immutable for the life of the mailbox in the normal case; bumped only
// on catastrophic events (mailbox deleted and recreated with same name).
type UIDValidity uint32

// ChangeSeq is the per-principal monotonic sequence in the state-change
// feed. See docs/design/server/architecture/05-sync-and-state.md.
type ChangeSeq uint64

// PrincipalKind labels a Principal as an individual user, a group, or a
// service account. Phase 1 uses only PrincipalKindUser; other kinds are
// defined so that protocol code does not grow ad-hoc branches later.
type PrincipalKind uint8

const (
	// PrincipalKindUnknown is the zero value; it must never appear in a
	// stored Principal and is returned only by uninitialized decoders.
	PrincipalKindUnknown PrincipalKind = iota
	// PrincipalKindUser is a human end-user principal with a mailbox.
	PrincipalKindUser
	// PrincipalKindGroup is an address that fans out to multiple members.
	PrincipalKindGroup
	// PrincipalKindService is a non-human API consumer (send API, webhook).
	PrincipalKindService
	// PrincipalKindSubAccount is a sub-principal: a mail container owned
	// by exactly one individual principal (its ParentPrincipalID),
	// carrying its own Mailbox tree, Identity set, Sieve scripts, and
	// JMAP state strings (REQ-SUBACCT-01). Never authenticatable
	// (REQ-SUBACCT-02): no auth path accepts a PrincipalKindSubAccount
	// row, and the store rejects a credential (PasswordHash/TOTPSecret)
	// on one. Excluded from the admin principal lists / user counts
	// (REQ-SUBACCT-06). Its mail counts against ParentPrincipalID's
	// quota, never its own (REQ-SUBACCT-05).
	PrincipalKindSubAccount
)

// PrincipalFlags is a bitfield of boolean attributes on a Principal.
type PrincipalFlags uint32

const (
	// PrincipalFlagDisabled suppresses authentication and delivery to this
	// principal without deleting it.
	PrincipalFlagDisabled PrincipalFlags = 1 << iota
	// PrincipalFlagIgnoreDownloadLimits exempts this principal from the
	// per-principal download bandwidth cap (REQ-STORE-24).
	PrincipalFlagIgnoreDownloadLimits
	// PrincipalFlagAdmin grants administrative privileges on the admin API.
	PrincipalFlagAdmin
	// PrincipalFlagTOTPEnabled indicates the principal has confirmed a
	// TOTP enrolment (the directory promotes pending -> enabled on the
	// first valid code). Stored separately from TOTPSecret so the secret
	// can remain opaque to the store and so enrolment state is cheap to
	// query without decoding the secret envelope.
	PrincipalFlagTOTPEnabled
	// PrincipalFlagBypassResponseDeadline exempts this principal from the
	// per-method response-time deadline enforced by the JMAP and IMAP
	// dispatchers (REQ-PERF-DEADLINE-21). Granted to operator accounts
	// running legitimately slow workloads (large bulk imports, archival
	// queries against external resources). Does NOT relax the un-indexed
	// scan ban (REQ-PERF-INDEX-08): that is a correctness rule, not a
	// performance gate.
	PrincipalFlagBypassResponseDeadline
	// PrincipalFlagSuperAdmin designates a global super-admin (REQ-ADM-307,
	// re #145). A super-admin sees all domains and performs server-wide
	// administration. It is always set alongside PrincipalFlagAdmin; a
	// principal that has PrincipalFlagAdmin but NOT PrincipalFlagSuperAdmin
	// is a domain-scoped operator whose visibility is restricted to the
	// domains it holds a domain:operator (or higher) grant on (epic #182,
	// re #237). Existing PrincipalFlagAdmin principals are auto-promoted to
	// super-admin by migration 0072 so no operator is locked out on upgrade.
	PrincipalFlagSuperAdmin
	// PrincipalFlagOperatorAccess records that a domain operator changed
	// something on the account, and so may hold a way into it. A gain in
	// rights of such an account resets its access (Metadata.GainRights).
	PrincipalFlagOperatorAccess
)

// Has reports whether f includes mask (every bit in mask is set in f).
// The zero-bit case is a no-op true: a caller asking whether no flags
// are set always succeeds.
func (f PrincipalFlags) Has(mask PrincipalFlags) bool {
	return f&mask == mask
}

// Principal is an authenticatable identity owning mailboxes, aliases, and
// configuration. It maps to the principals table in the metadata store.
type Principal struct {
	// ID is the stable primary key assigned by the store.
	ID PrincipalID
	// Kind classifies the principal (user, group, service).
	Kind PrincipalKind
	// CanonicalEmail is the principal's primary address in lowercase.
	CanonicalEmail string
	// DisplayName is an optional human-friendly label.
	DisplayName string
	// PasswordHash is the Argon2id-encoded hash of the principal's
	// password (REQ-AUTH-20 / REQ-NFR-100). Empty for principals that
	// authenticate only via OIDC.
	PasswordHash string
	// TOTPSecret holds the encrypted TOTP shared secret, or nil if TOTP
	// is not enrolled. The envelope format is the directory subsystem's
	// responsibility; the store treats it as opaque bytes.
	TOTPSecret []byte
	// QuotaBytes is the mailbox quota ceiling (REQ-STORE-50); 0 means
	// unlimited.
	QuotaBytes int64
	// Flags is the bitfield of PrincipalFlag* toggles.
	Flags PrincipalFlags
	// SeenAddressesEnabled controls whether the server seeds SeenAddress rows
	// for this principal (REQ-SET-15). Defaults to true; set to false to
	// disable seeding and immediately purge all existing rows.
	SeenAddressesEnabled bool
	// AvatarBlobHash is the BLAKE3 hex hash of the principal's profile-
	// picture blob (REQ-SET-03b). Empty when no picture is set. Maintained
	// as the writethrough target of Identity/set on the synthesised default
	// identity so cross-user lookups (chat, mail thread headers) can resolve
	// the picture without leaking the in-process identity overlay.
	AvatarBlobHash string
	// AvatarBlobSize is the byte size of the avatar blob; zero when unset.
	AvatarBlobSize int64
	// XFaceEnabled controls whether outbound messages from this principal's
	// default identity carry the legacy X-Face / modern Face headers
	// (REQ-SET-03b / REQ-MAIL-45). Default false.
	XFaceEnabled bool
	// ClientlogTelemetryEnabled is the per-user override for client-log
	// behavioural telemetry (REQ-OPS-208, REQ-CLOG-06). nil means the
	// principal inherits the system-config default
	// ([clientlog.defaults].telemetry_enabled). A non-nil value takes
	// precedence over the system default in either direction. Only
	// kind=log and kind=vital events are gated; kind=error is always sent.
	ClientlogTelemetryEnabled *bool
	// ParentPrincipalID is non-zero only when Kind ==
	// PrincipalKindSubAccount: the id of the owning individual principal
	// (REQ-SUBACCT-01). Zero for every ordinary principal (individual,
	// group, service). A sub-account's mail counts against this
	// principal's quota (REQ-SUBACCT-05); the sub-principal's own
	// QuotaBytes / UsedBytes are unused and always zero.
	ParentPrincipalID PrincipalID
	// CreatedAt is the instant the principal row was inserted.
	CreatedAt time.Time
	// UpdatedAt is the instant of the most recent mutation to the row.
	UpdatedAt time.Time
}

// IsSubAccount reports whether p is a sub-principal (REQ-SUBACCT-01):
// not itself authenticatable, and reached only via the parent's own
// session (REQ-SUBACCT-02).
func (p Principal) IsSubAccount() bool {
	return p.Kind == PrincipalKindSubAccount
}

// IsAuthenticatable reports whether p may be treated as the successful
// outcome of authentication on ANY protocol surface: not disabled, and
// not a sub-principal (REQ-SUBACCT-02 -- "rejected on every auth path").
// This is the single choke point every seam that resolves a principal
// for authentication purposes must call, regardless of credential kind
// (password, Bearer API key, session cookie, OIDC-linked token, OAuth2
// grant): session-cookie login and verification, device tokens, the
// OAuth2 authorization-code grant (password/TOTP and federated legs
// alike), SASL PLAIN/LOGIN/OAUTHBEARER/XOAUTH2 (IMAP, SMTP submission,
// ManageSieve), and the Bearer-API-key resolution shared by protoadmin,
// protojmap, and protosend. A caller that loads a Principal by id (from
// an API key, a session cookie, or an OIDC link) and intends to grant
// access based on that id MUST check this before doing so -- checking
// only PrincipalFlagDisabled is not sufficient once sub-principals
// exist, because a sub-principal is never disabled by that flag but is
// still never authenticatable.
func (p Principal) IsAuthenticatable() bool {
	return !p.Flags.Has(PrincipalFlagDisabled) && p.Kind != PrincipalKindSubAccount
}

// NamedSieveScript is one entry in the per-principal multi-script
// table ManageSieve (RFC 5804) operates on. The runtime delivery
// path uses the legacy GetSieveScript / SetSieveScript single-slot
// API; SetActiveSieveScript synchronously copies the chosen script
// into that slot.
type NamedSieveScript struct {
	// Name is the operator-visible script identifier (RFC 5804
	// scriptname-string).
	Name string
	// IsActive is true when this script is the one
	// SetActiveSieveScript has currently flipped active. Exactly one
	// row per principal can carry this flag; the store enforces the
	// invariant via a partial unique index.
	IsActive bool
	// UpdatedAt is the instant of the last PUTSCRIPT / RENAMESCRIPT
	// / SETACTIVE that touched this row.
	UpdatedAt time.Time
}

// Alias maps an email address to a target Principal or to an external
// email address. See REQ-STORE (aliases table in
// docs/design/server/architecture/02-storage-architecture.md §Schema).
//
// Exactly one of TargetPrincipal / TargetAddress is set (issue #181):
// TargetPrincipal != 0 for an internal alias (the pre-existing shape);
// TargetAddress != "" for an alias that forwards inbound mail to an
// address outside this deployment. The store's InsertAlias enforces
// the invariant and returns ErrInvalidArgument on violation.
type Alias struct {
	// ID is the stable primary key.
	ID AliasID
	// LocalPart is the local portion of the alias address (before '@').
	LocalPart string
	// Domain is the domain portion of the alias address (after '@').
	Domain string
	// TargetPrincipal is the principal receiving mail sent to this
	// alias. Zero when TargetAddress is set instead.
	TargetPrincipal PrincipalID
	// TargetAddress is the external email address (full addr-spec,
	// lower-cased) this alias forwards inbound mail to. Empty when
	// TargetPrincipal is set instead. Forwarding mechanics (return-path
	// handling, loop protection, DSN ownership) live in
	// internal/protosmtp; the store only persists the routing target
	// (re #181, riding the #63 redirect-to-outbound-queue substrate).
	TargetAddress string
	// ExpiresAt is non-nil when the alias is time-limited; the store
	// treats expired aliases as non-existent for routing purposes.
	ExpiresAt *time.Time
	// CreatedAt is the insert instant.
	CreatedAt time.Time
}

// Domain is a DNS domain the server considers local (inbound mail for
// addresses in this domain is delivered locally).
type Domain struct {
	// Name is the lowercase domain (no trailing dot).
	Name string
	// IsLocal is true when this server is authoritative for mail in the
	// domain. False rows are reserved for future "known remote" uses.
	IsLocal bool
	// CreatedAt is the insert instant.
	CreatedAt time.Time
}

// MailboxAttributes is a bitfield encoding IMAP SPECIAL-USE attributes and
// related per-mailbox booleans (RFC 6154 §2 + implementation extensions).
type MailboxAttributes uint32

const (
	// MailboxAttrInbox marks the principal's INBOX.
	MailboxAttrInbox MailboxAttributes = 1 << iota
	// MailboxAttrSent marks the \Sent SPECIAL-USE folder.
	MailboxAttrSent
	// MailboxAttrDrafts marks the \Drafts SPECIAL-USE folder.
	MailboxAttrDrafts
	// MailboxAttrTrash marks the \Trash SPECIAL-USE folder.
	MailboxAttrTrash
	// MailboxAttrJunk marks the \Junk SPECIAL-USE folder.
	MailboxAttrJunk
	// MailboxAttrArchive marks the \Archive SPECIAL-USE folder.
	MailboxAttrArchive
	// MailboxAttrFlagged marks the \Flagged virtual folder.
	MailboxAttrFlagged
	// MailboxAttrSubscribed records IMAP SUBSCRIBE state (RFC 3501 §6.3.6).
	MailboxAttrSubscribed
)

// RoleAttributes is the mask of SPECIAL-USE attribute bits that each mark an
// account-unique role: RFC 8621 §2 requires that no two Mailboxes in the
// same Account share a Role, and this is exactly the set of bits
// roleFromAttributes (internal/protojmap/mail/mailbox) maps to a JMAP role
// string.
const RoleAttributes = MailboxAttrInbox | MailboxAttrSent | MailboxAttrDrafts |
	MailboxAttrTrash | MailboxAttrJunk | MailboxAttrArchive | MailboxAttrFlagged

// FindMailboxByRoleAttr returns the first mailbox in mailboxes whose
// attributes share a role bit with attrs (restricted to RoleAttributes),
// skipping excludeID. Used by every mailbox-create/role-assignment path
// (JMAP Mailbox/set, IMAP CREATE-SPECIAL-USE, the IMAP-import folder
// mapping) to resolve or refuse a duplicate role so the uniqueness check
// cannot drift between callers (re #509). Returns ok=false when attrs
// carries no role bit or no existing mailbox shares one.
func FindMailboxByRoleAttr(mailboxes []Mailbox, attrs MailboxAttributes, excludeID MailboxID) (Mailbox, bool) {
	want := attrs & RoleAttributes
	if want == 0 {
		return Mailbox{}, false
	}
	for _, mb := range mailboxes {
		if mb.ID == excludeID {
			continue
		}
		if mb.Attributes&want != 0 {
			return mb, true
		}
	}
	return Mailbox{}, false
}

// MailboxDisposition classifies how a category (a label, modelled as a
// Mailbox) renders in a client's inbox lanes (ADR-0004,
// docs/design/web/requirements/05-categorisation.md REQ-CAT-01/04/05/10/11).
// A multi-category message appears in exactly one lane, decided by the
// disposition of the highest-priority category it carries.
type MailboxDisposition string

const (
	// MailboxDispositionNone is a plain mailbox/label with no special
	// inbox rendering. The default for every mailbox.
	MailboxDispositionNone MailboxDisposition = "none"
	// MailboxDispositionPinned renders as its own inbox tab. At most
	// five mailboxes per principal may carry this disposition
	// (REQ-CAT-11); the store does not enforce the limit itself — see
	// Metadata.CountPinnedMailboxes.
	MailboxDispositionPinned MailboxDisposition = "pinned"
	// MailboxDispositionBundled collapses its messages to one summary
	// row in the inbox.
	MailboxDispositionBundled MailboxDisposition = "bundled"
	// MailboxDispositionDaily digests its messages once a day.
	MailboxDispositionDaily MailboxDisposition = "daily"
	// MailboxDispositionWeekly digests its messages once a week.
	MailboxDispositionWeekly MailboxDisposition = "weekly"
	// MailboxDispositionFiled labels and archives its messages out of
	// the inbox entirely.
	MailboxDispositionFiled MailboxDisposition = "filed"
)

// ValidMailboxDisposition reports whether s is one of the six
// MailboxDisposition enum values.
func ValidMailboxDisposition(s MailboxDisposition) bool {
	switch s {
	case MailboxDispositionNone, MailboxDispositionPinned, MailboxDispositionBundled,
		MailboxDispositionDaily, MailboxDispositionWeekly, MailboxDispositionFiled:
		return true
	}
	return false
}

// Mailbox is a named folder owned by a Principal. Mailboxes form a
// hierarchy via ParentID; the root has ParentID == 0.
type Mailbox struct {
	// ID is the stable primary key.
	ID MailboxID
	// PrincipalID is the owning principal.
	PrincipalID PrincipalID
	// ParentID is the containing mailbox; 0 means a top-level mailbox.
	ParentID MailboxID
	// Name is the mailbox name as seen by the client (RFC 3501 mailbox
	// name, utf-8-encoded per RFC 6855). The metadata store does not
	// canonicalize; callers must.
	Name string
	// Attributes is the SPECIAL-USE + subscription bitfield.
	Attributes MailboxAttributes
	// UIDValidity is the IMAP UIDVALIDITY for this mailbox.
	UIDValidity UIDValidity
	// UIDNext is the UID that will be assigned to the next APPEND /
	// delivered message (RFC 3501 §7.3.1).
	UIDNext UID
	// HighestModSeq is the maximum ModSeq of any message in the mailbox
	// (RFC 7162 §3.1.1), advanced atomically with each mutation.
	HighestModSeq ModSeq
	// Color is the optional JMAP-only mailbox colour extension
	// (REQ-PROTO-56 / REQ-STORE-34). When non-nil it is a hex literal
	// of the form "#RRGGBB" (six hex digits, leading '#'); nil means
	// unset and clients render their own default. Not advertised on
	// the IMAP wire — IMAP has no keyword for mailbox colour.
	Color *string
	// SortOrder is the JMAP Mailbox.sortOrder property (RFC 8621 §2.1).
	// Lower values sort first; 0 is the default. Clients use this to
	// reorder the mailbox list independently of the name.
	SortOrder uint32
	// Disposition classifies how this label renders in a client's inbox
	// lanes (issue #333). Defaults to MailboxDispositionNone.
	Disposition MailboxDisposition
	// Priority is this mailbox's position in its principal's
	// user-ordered ranked-label list; lower values rank higher. nil
	// means unranked. Metadata.ReorderMailboxPriority keeps the set of
	// non-nil values dense (0..n-1) per principal.
	Priority *int
	// CreatedAt is the insert instant.
	CreatedAt time.Time
	// UpdatedAt is the instant of the most recent mutation.
	UpdatedAt time.Time
}

// MessageFlags is the bitfield of IMAP system flags (RFC 3501 §2.3.2).
// Keyword flags — user-defined labels — are carried separately in
// Message.Keywords to preserve their names.
type MessageFlags uint16

const (
	// MessageFlagSeen corresponds to the IMAP \Seen flag.
	MessageFlagSeen MessageFlags = 1 << iota
	// MessageFlagAnswered corresponds to \Answered.
	MessageFlagAnswered
	// MessageFlagFlagged corresponds to \Flagged.
	MessageFlagFlagged
	// MessageFlagDeleted corresponds to \Deleted.
	MessageFlagDeleted
	// MessageFlagDraft corresponds to \Draft.
	MessageFlagDraft
	// MessageFlagRecent corresponds to \Recent (RFC 3501, removed in IMAP4rev2
	// but retained for RFC 3501 compatibility).
	MessageFlagRecent
)

// SystemKeywordFlag maps a JMAP-wire system keyword (e.g. "$seen",
// "$flagged", "$answered", "$draft") to its MessageFlags bit. Returns
// (0, false) for non-system keywords (custom labels stored in the
// per-(message, mailbox) keywords list). Compare is case-insensitive
// per RFC 8621 keyword semantics. Centralised here so the JMAP filter
// translator and both store backends agree on the mapping.
func SystemKeywordFlag(kw string) (MessageFlags, bool) {
	switch strings.ToLower(kw) {
	case "$seen":
		return MessageFlagSeen, true
	case "$answered":
		return MessageFlagAnswered, true
	case "$flagged":
		return MessageFlagFlagged, true
	case "$draft":
		return MessageFlagDraft, true
	}
	return 0, false
}

// Envelope is the cached RFC 5322 envelope summary used by IMAP STATUS /
// FETCH ENVELOPE (RFC 3501 §7.4.2) and JMAP Email properties without
// re-parsing the blob body.
type Envelope struct {
	// Subject is the decoded Subject header.
	Subject string
	// From is the raw From header value (list in display form).
	From string
	// To is the raw To header value.
	To string
	// Cc is the raw Cc header value.
	Cc string
	// Bcc is the raw Bcc header value.
	Bcc string
	// ReplyTo is the raw Reply-To header value.
	ReplyTo string
	// MessageID is the decoded Message-ID header (without angle brackets).
	MessageID string
	// InReplyTo is the decoded In-Reply-To header.
	InReplyTo string
	// References holds the raw References header value. This is used
	// exclusively for thread resolution at ingest time: InsertMessage
	// checks both InReplyTo and References to find an ancestor message
	// in the same thread, so that messages related by References but not
	// by a direct In-Reply-To pair still land in the same thread per
	// RFC 8621 sec 8.1. Not surfaced on the IMAP ENVELOPE response (which
	// has no References slot); the JMAP render path reads References from
	// the blob directly.
	References string
	// Date is the parsed Date header; zero value if absent or unparsable.
	Date time.Time
}

// InsertMessageItem is one entry in a batched InsertMessages call.
// See store.Metadata.InsertMessages for the contract.
type InsertMessageItem struct {
	// Message is the mailbox-independent metadata.
	Message Message
	// Targets is the per-(message, mailbox) state, one entry per
	// mailbox membership.
	Targets []MessageMailbox
}

// InsertMessageResult is the per-item return shape of InsertMessages.
// The UID and ModSeq are sampled from the first target (mirroring the
// InsertMessage single-item return).
type InsertMessageResult struct {
	UID    UID
	ModSeq ModSeq
}

// InsertMessagesOptions controls per-batch behaviour for the bulk
// InsertMessages path. Zero value matches the per-message
// InsertMessage semantics.
type InsertMessagesOptions struct {
	// SkipThreading skips the per-message thread-resolution lookup
	// (an indexed SELECT against the messages table whose cost grows
	// with the table size; non-trivial during large imports). Imported
	// messages land with thread_id = 0; the operator runs
	// RethreadPrincipal at end-of-import to compute threads in one
	// amortised pass.
	SkipThreading bool
}

// RethreadOptions controls Metadata.RethreadPrincipal. The zero value
// is the bulk-import / sub-account-migration default: fill in
// thread_id for messages that don't have one yet, and write the
// result.
type RethreadOptions struct {
	// Force recomputes thread_id for every message, including ones
	// that already carry a non-zero value, so a stale assignment made
	// under an older threading rule is replaced by what the current
	// rule computes. False leaves already-threaded rows untouched.
	Force bool

	// DryRun computes the result without writing it back to the
	// store, so the returned count previews what an apply run would
	// change.
	DryRun bool
}

// EmailQueryFastSort selects the column the SQL fast path orders by.
// Only numeric columns are supported; text-collation sorts (subject,
// from, to) require ICU-aware ORDER BY which the SQL backends do not
// guarantee, so the JMAP layer must keep the Go-side sort path for
// those properties.
type EmailQueryFastSort string

const (
	// EmailQueryFastSortReceivedAt sorts by the message's received-at
	// timestamp (the JMAP "receivedAt" property).
	EmailQueryFastSortReceivedAt EmailQueryFastSort = "receivedAt"
	// EmailQueryFastSortSentAt sorts by the envelope Date header
	// (the JMAP "sentAt" property).
	EmailQueryFastSortSentAt EmailQueryFastSort = "sentAt"
	// EmailQueryFastSortSize sorts by the message body size.
	EmailQueryFastSortSize EmailQueryFastSort = "size"
	// EmailQueryFastSortID sorts by the message primary key (mostly a
	// stable tiebreak; rarely useful as a primary sort).
	EmailQueryFastSortID EmailQueryFastSort = "id"
)

// EmailQueryFastOpts is the SQL-pushable subset of the JMAP Email/query
// FilterCondition + sort + pagination. See Metadata.QueryEmailFast for
// the full contract; predicates not representable here (hasAttachment,
// body, non-cached headers, thread-keyword aggregation, FTS text)
// require the JMAP layer's slow path.
//
// All filter pointers are optional; nil means "no constraint".
type EmailQueryFastOpts struct {
	// InMailbox restricts results to a single mailbox membership. When
	// nil, the query spans every mailbox owned by the principal (shared
	// mailboxes via ACL are NOT included; the JMAP layer must fall
	// back to the slow path when the user can see ACL-shared mailboxes
	// and the filter is account-wide).
	InMailbox *MailboxID
	// InMailboxOtherThan excludes the listed mailboxes from the result
	// set. Combined with InMailbox via AND.
	InMailboxOtherThan []MailboxID
	// NotInMailbox rejects a message that holds a membership in ANY of
	// the listed mailboxes, regardless of what other mailboxes it also
	// belongs to. This backs the JMAP layer's herold `notInMailbox`
	// filter condition (issue #467): unlike InMailboxOtherThan, which
	// implements RFC 8621's "in at least one mailbox outside this list"
	// semantics, NotInMailbox is a plain membership exclusion — the
	// predicate the suite's inbox view needs to hide Junk without
	// re-admitting a message that also sits in Trash.
	NotInMailbox []MailboxID
	// Before bounds received-at strictly less than this instant.
	Before *time.Time
	// After bounds received-at strictly greater than this instant.
	After *time.Time
	// MinSize, MaxSize bound the body size in bytes (inclusive).
	MinSize *int64
	MaxSize *int64
	// HasKeyword requires the message to carry the given keyword
	// (matched per-(message, mailbox) on the join row that produced the
	// hit). Empty string means "no constraint".
	//
	// System keywords ($seen, $answered, $flagged, $draft) are mapped to
	// the message_mailboxes.flags bitmask; everything else is compared
	// against the lowercased CSV in message_mailboxes.keywords_csv.
	// The caller must lowercase the keyword before passing it here; the
	// JMAP layer's filter walker already does so via messageHasKeyword.
	HasKeyword string
	// NotKeyword forbids the given keyword on the matched
	// (message, mailbox) row. Same encoding rules as HasKeyword.
	NotKeyword string
	// SortBy selects the ORDER BY column. Empty defaults to
	// EmailQueryFastSortReceivedAt.
	SortBy EmailQueryFastSort
	// SortAscending picks ASC over DESC. Default is descending (matches
	// the suite's "newest first" inbox view).
	SortAscending bool
	// Position is the zero-based row offset. Negative is rejected.
	Position int
	// Limit caps the number of returned rows. 0 means no caller-supplied
	// cap; the store applies an internal ceiling.
	Limit int
	// CalculateTotal additionally runs a COUNT(*) over the same WHERE
	// clause and populates EmailQueryFastResult.Total.
	CalculateTotal bool
}

// ThreadMessageRow is one membership row returned by
// Metadata.ListThreadsByKeys. The store flattens the threaded /
// un-threaded distinction at SQL level: the Key field equals the
// stored thread_id when nonzero, or the message id otherwise.
// JMAP Thread/get groups rows by Key and sorts by ReceivedAt + ID
// to render the thread-membership list.
type ThreadMessageRow struct {
	Key        uint64
	MessageID  MessageID
	ReceivedAt time.Time
}

// EmailQueryFastResult is the response from Metadata.QueryEmailFast.
// IDs and ThreadIDs are parallel slices of the same length; ThreadIDs[i]
// is the thread_id of the message with id IDs[i] (0 when the message
// has not yet been threaded). Total is meaningful only when the request
// set CalculateTotal.
type EmailQueryFastResult struct {
	IDs       []MessageID
	ThreadIDs []uint64
	Total     int
}

// MessageMailbox holds the per-(message, mailbox) state as required by
// RFC 9051 §2.3.1.1 and REQ-STORE-36..38. One row in this struct
// corresponds to one row in the message_mailboxes join table.
//
// A message that lives in N mailboxes has N MessageMailbox entries,
// each with an independent UID, MODSEQ, flags, and keyword set.
// Callers that operate on a single mailbox (IMAP, most JMAP paths)
// receive the relevant entry pre-joined; multi-mailbox callers (JMAP
// mailboxIds rendering) iterate over Message.Mailboxes.
type MessageMailbox struct {
	// MessageID is the owning message (join key).
	MessageID MessageID
	// MailboxID is the containing mailbox (join key).
	MailboxID MailboxID
	// UID is the IMAP UID within MailboxID. Per-mailbox, not global.
	UID UID
	// ModSeq is the IMAP CONDSTORE modification sequence for this
	// (message, mailbox) pair. A flag change in mailbox A does not
	// bump the ModSeq in mailbox B.
	ModSeq ModSeq
	// Flags is the system-flag bitfield for this mailbox membership.
	Flags MessageFlags
	// Keywords is the list of user-defined IMAP keyword flags for this
	// mailbox membership (lowercase, per RFC 5788).
	Keywords []string
	// SnoozedUntil is the wake-up deadline for the JMAP snooze
	// extension (REQ-PROTO-49). Atomicity invariant: non-nil iff
	// Keywords contains "$snoozed". Enforced at the store boundary;
	// direct callers use SetSnooze.
	SnoozedUntil *time.Time
	// WakeMailboxID is the mailbox the message is added to when the
	// snooze wakes (issue #274). Set alongside SnoozedUntil by
	// SetSnooze; nil means no destination was chosen (the wake-time
	// caller resolves the principal's Inbox, or wakes the message in
	// place when the principal has no Inbox). Cleared together with
	// SnoozedUntil when the snooze is cleared.
	WakeMailboxID *MailboxID
	// ReceivedTo is the envelope RCPT TO that produced this fan-out row
	// (REQ-FLOW-33). One canonicalised address, post-alias-expansion,
	// in the form accepted by the local listener. Empty string is the
	// explicit "unknown / pre-feature" sentinel: the render path treats
	// it as "do not inject the X-Herold-Recipient header" (REQ-FLOW-34).
	// Inbound SMTP fan-out (task #17) populates this on each new row;
	// existing call sites that do not pass the value store the empty
	// default. Outbound submissions strip the header before persist
	// (REQ-FLOW-35).
	ReceivedTo string
}

// Message is the mailbox-independent metadata for a delivered message.
// The message body is stored once by content hash (Blob) and referenced
// by hash. Per-(message, mailbox) state (UID, MODSEQ, flags, keywords)
// lives in MessageMailbox rows accessible via the Mailboxes field.
//
// For single-mailbox read paths (IMAP, most JMAP paths), the store
// populates the convenience fields MailboxID / UID / ModSeq / Flags /
// Keywords / SnoozedUntil from the first (or only) Mailboxes entry so
// existing callers do not need to change. Multi-mailbox callers should
// iterate Mailboxes directly.
type Message struct {
	// ID is the stable primary key.
	ID MessageID
	// PrincipalID is the owning principal (denormalised for query speed).
	// Required on insert; populated on read.
	PrincipalID PrincipalID

	// -- Convenience fields populated from the first Mailboxes entry ---
	// These are valid when the Message was returned by a mailbox-scoped
	// query (ListMessages, GetMessage with a mailbox context). Do not
	// rely on them when iterating a multi-mailbox response.

	// MailboxID is the first (or only) mailbox this message belongs
	// to. For an unscoped read (GetMessage with mailboxID == 0) "first"
	// means whichever membership has the lowest MailboxID -- an
	// arbitrary but deterministic tie-break, NOT a guarantee that the
	// named mailbox is the principal's Inbox (re #472). A message can
	// carry a surviving membership in a lower-numbered mailbox after
	// ReparentMessage (sub-account promotion, #227) while its Inbox
	// membership sits at a higher id. A consumer that means the Inbox
	// specifically must resolve it explicitly -- via ResolveInboxMailbox
	// against the principal's mailbox list, or via the mailbox id named
	// by the triggering StateChange's ParentEntityID -- rather than
	// read this field.
	MailboxID MailboxID
	// UID is the IMAP UID within MailboxID.
	UID UID
	// ModSeq is the IMAP CONDSTORE modification sequence for MailboxID.
	ModSeq ModSeq
	// Flags is the system-flag bitfield for MailboxID.
	Flags MessageFlags
	// Keywords is the list of user-defined IMAP keyword flags for MailboxID.
	Keywords []string
	// SnoozedUntil is the snooze deadline for MailboxID.
	SnoozedUntil *time.Time
	// ReceivedTo is the envelope RCPT TO that produced the per-mailbox
	// membership in MailboxID (REQ-FLOW-33). Empty when the membership
	// pre-dates the feature or was created outside the inbound delivery
	// path. Render-time consumers (Email/get, IMAP FETCH BODY[], blob
	// download) read this to inject the `X-Herold-Recipient` header
	// (REQ-FLOW-34).
	ReceivedTo string

	// -- Mailbox-independent fields ------------------------------------

	// InternalDate is the IMAP INTERNALDATE (RFC 3501 §2.3.3) — the
	// instant the server took ownership of the message.
	InternalDate time.Time
	// ReceivedAt is the instant the message was accepted by the receiving
	// transport; equals InternalDate for locally-delivered mail.
	ReceivedAt time.Time
	// Size is the RFC 822 size of the message body in bytes.
	Size int64
	// Blob is the content-addressed reference to the message body.
	Blob BlobRef
	// ThreadID groups this message with related messages per RFC 5256
	// (REFERENCES algorithm). 0 means the message is not yet threaded.
	ThreadID uint64
	// Envelope is the cached parsed envelope (for STATUS / FETCH without
	// touching the blob).
	Envelope Envelope

	// InternalizePending is set when the message was inserted by an
	// importer that intentionally skipped delivery-time external-image
	// internalization (17-external-images.md REQ-EXTIMG-91). The first
	// JMAP Email/get on the message runs the rewriter, replaces the
	// stored body, and clears the flag (REQ-EXTIMG-93..94). False for
	// every message stored by live SMTP delivery.
	InternalizePending bool

	// FailedImageCount is the number of external images that could not
	// be internalized and were placeholdered instead (17-external-
	// images.md REQ-EXTIMG-71/73, issue #162). Exposed to JMAP
	// Email/get as the failedImageCount badge property so the client
	// can offer a retry affordance. 0 means every image internalized
	// or the message never carried external images.
	FailedImageCount int

	// FailedImageState is the opaque, server-only retry record for the
	// images counted by FailedImageCount: an
	// extimg.EncodeRetainedState-produced blob carrying the failed
	// URLs, a splice-back HTML template, and the original DKIM
	// verdict. The store never interprets this value -- only the JMAP
	// Email/retryImages handler decodes it (via
	// extimg.DecodeRetainedState) to drive a retry. It MUST NOT be
	// serialised into any JMAP/IMAP response; empty string means
	// nothing is retained.
	FailedImageState string

	// RetryableFailedImageCount is the subset of FailedImageCount whose
	// extimg.FetchOutcome.Retryable() is true (issue #271): the number
	// of failed images a retry may still resolve. Computed by
	// extimg.DeriveFailureSignal from the same per-outcome
	// FailureCounts tally that produces FailedImageState, and persisted
	// alongside it. Exposed to JMAP Email/get as
	// retryableFailedImageCount; the client shows the "retry images"
	// affordance iff this is > 0.
	RetryableFailedImageCount int

	// FailedImageReason is the stable category derived from the
	// permanent (non-retryable) subset of FailedImageCount, computed by
	// extimg.DeriveFailureSignal: one of "blocked_by_policy",
	// "not_found", "unsupported", "too_large", "other", or "" when
	// there are no permanent failures (every failure is retryable, or
	// there are no failures at all). Exposed to JMAP Email/get as
	// failedImageReason (null when empty).
	FailedImageReason string

	// SnoozeWokeAt and SnoozeWokeFor are the wake marker for the JMAP
	// snooze extension (issue #469): the instant the wake-up worker
	// released a due snooze, and the deadline (the erstwhile
	// SnoozedUntil) that fell due. Both nil until a reminder has fired
	// and stay nil, or return to nil, once the marker is cleared.
	// Message-level (unlike SnoozedUntil, which is per-mailbox
	// membership) because a wake can add the message to a mailbox
	// other than the one the snooze was set from -- the marker must
	// still be visible there. Written by Metadata.ReleaseSnooze;
	// cleared by Metadata.UpdateMessageFlags when the message gains
	// $seen and by Metadata.SetSnooze when the message is snoozed
	// again. Exposed to JMAP Email/get as snoozeWokeAt / snoozeWokeFor
	// (both UTCDate, null when unset).
	SnoozeWokeAt  *time.Time
	SnoozeWokeFor *time.Time

	// Preview is the precomputed RFC 8621 Email.preview value: the first
	// 256 characters of the plain-text body. Empty string when
	// BodyMetaComputed is false (not yet computed by the background
	// sweep worker). Authoritative only when BodyMetaComputed is true.
	Preview string

	// HasAttachment is true when the message contains at least one
	// non-inline attachment part. False until BodyMetaComputed is true.
	// Authoritative only when BodyMetaComputed is true.
	HasAttachment bool

	// BodyMetaComputed is false (0) until the background sweep worker
	// has called SetMessageBodyMeta for this message. When true,
	// Preview and HasAttachment are authoritative and may be served
	// directly to JMAP Email/get callers without touching the blob.
	BodyMetaComputed bool

	// DeliveryDisposition is the disposition the ingest path (SMTP
	// delivery) recorded for this message at the moment it was first
	// inserted -- e.g. filed to the recipient's Inbox vs. filed to
	// Junk. It is set once, by the caller, before InsertMessage /
	// InsertMessages is called, and is never recomputed from current
	// mailbox membership (see store.MessageDeliveryDisposition,
	// types_messageresearch.go, re #143). Zero value
	// (DeliveryDispositionUnknown) means the row predates disposition
	// recording, or was written by a path (JMAP import, IMAP APPEND,
	// bulk import, Sieve redirect fan-out) that does not represent an
	// SMTP-ingest disposition decision.
	DeliveryDisposition MessageDeliveryDisposition

	// IngestSource records which ingest path produced this row (re
	// #143), set once by the caller before InsertMessage / InsertMessages
	// and never recomputed. See store.MessageIngestSource,
	// types_messageresearch.go. The zero value
	// (IngestSourceUnknown) means the row predates ingest-source
	// recording (migration 0105) or was written by a caller that has
	// not been updated to set it.
	IngestSource MessageIngestSource

	// IngestSourceRef is ingest-path-specific free text alongside
	// IngestSource: the import account name for IngestSourceIMAPImport,
	// the mailing list address for IngestSourceMailingListArchive, empty
	// for every other source.
	IngestSourceRef string

	// -- Multi-mailbox membership (REQ-STORE-36) -----------------------

	// Mailboxes is the full set of per-(message, mailbox) rows for this
	// message, populated when the caller requests multi-mailbox data
	// (e.g. JMAP Email/get with mailboxIds). In single-mailbox paths the
	// slice contains exactly one entry (matching the convenience fields
	// above). May be nil when the caller has not requested it.
	Mailboxes []MessageMailbox
}

// MessageFilter narrows a ListMessages read. Zero values mean "no
// constraint"; Limit is capped at 1000 server-side regardless of
// caller input.
type MessageFilter struct {
	// AfterUID is the keyset cursor: only messages with UID > AfterUID
	// are returned. Callers paginate by setting AfterUID to the last
	// UID seen in the previous page.
	AfterUID UID
	// Limit caps the number of returned rows. 0 applies the default
	// cap of 1000. Values above 1000 are silently lowered to 1000.
	Limit int
	// WithEnvelope, when true, requests that the backend populate
	// Message.Envelope. Callers that only need UID/Flags skip this to
	// avoid the extra columns. Backends are free to ignore it and
	// always populate the envelope; the flag is a permission to skip,
	// not a requirement.
	WithEnvelope bool
	// ReceivedBefore, when non-nil, restricts results to messages whose
	// InternalDate is strictly before this instant. Used by the trash
	// retention sweeper (REQ-STORE-90) to page through aged-out messages
	// without loading the full mailbox.
	ReceivedBefore *time.Time
}

// BlobRef names a content-addressed blob in the blob store. A blob's
// identity is its BLAKE3 hash of the canonicalized message bytes (RFC 5322
// CRLF-normalized). Hash is lowercase hex.
type BlobRef struct {
	// Hash is the lowercase hex BLAKE3 digest of the canonical bytes.
	Hash string
	// Size is the length of the stored blob in bytes.
	Size int64
}

// EntityKind names a JMAP-style datatype on the change feed. The set is
// open — v1 emits only the email/mailbox kinds; future kinds (e.g.
// addressbook, card, calendar, event) extend additively per
// docs/design/server/architecture/05-sync-and-state.md §Forward-compatibility.
//
// Consumers MUST dispatch on the string value (e.g.
// `change.Kind == EntityKindEmail`) and ignore unknown kinds, so a
// later wave can add a new datatype without touching the dispatch
// core in protoimap, protojmap, or the FTS worker.
type EntityKind string

const (
	// EntityKindMailbox is a JMAP `Mailbox` (also IMAP folder).
	EntityKindMailbox EntityKind = "mailbox"
	// EntityKindEmail is a JMAP `Email` (an IMAP message row).
	EntityKindEmail EntityKind = "email"
	// EntityKindEmailSubmission is a JMAP `EmailSubmission` row.
	EntityKindEmailSubmission EntityKind = "email_submission"
	// EntityKindIdentity is a JMAP `Identity` row.
	EntityKindIdentity EntityKind = "identity"
	// EntityKindVacationResponse is a JMAP `VacationResponse` row.
	EntityKindVacationResponse EntityKind = "vacation_response"
	// EntityKindAddressBook is a JMAP `AddressBook` row (REQ-PROTO-55,
	// RFC 9553). The state-change feed carries (Kind, EntityID =
	// AddressBookID, ParentEntityID = 0, Op).
	EntityKindAddressBook EntityKind = "address_book"
	// EntityKindContact is a JMAP `Contact` row (RFC 9553 JSContact).
	// The feed carries (Kind, EntityID = ContactID, ParentEntityID =
	// AddressBookID, Op) so per-book IMAP-IDLE-style filters dispatch
	// without a join.
	EntityKindContact EntityKind = "contact"
	// EntityKindCalendar is a JMAP `Calendar` row (REQ-PROTO-54,
	// RFC 8984). The state-change feed carries (Kind, EntityID =
	// CalendarID, ParentEntityID = 0, Op).
	EntityKindCalendar EntityKind = "calendar"
	// EntityKindCalendarEvent is a JMAP `CalendarEvent` row
	// (RFC 8984 JSCalendar). The feed carries (Kind, EntityID =
	// CalendarEventID, ParentEntityID = CalendarID, Op) so per-calendar
	// CalDAV-style filters dispatch without a join.
	EntityKindCalendarEvent EntityKind = "calendar_event"
	// EntityKindPushSubscription is a JMAP `PushSubscription` row
	// (REQ-PROTO-120 / RFC 8620 §7.2). The feed carries (Kind,
	// EntityID = PushSubscriptionID, ParentEntityID = 0, Op) so per-
	// principal subscription churn flows through the same change-feed
	// shape every other datatype uses; clients that subscribe to
	// "PushSubscription" via EventSource see their own administrative
	// changes (other devices that the same user logged in from).
	EntityKindPushSubscription EntityKind = "push_subscription"
	// EntityKindInternalizeStatus is the synthetic kind the extimg
	// internalize-worker writes to drive the EventSource push channel
	// (REQ-EXTIMG-BG-INTERNAL-20..23). It carries no entity row and is
	// produced exactly once per non-empty processed worker batch as a
	// cause = 'user' marker so the push loop arms its flush timer; the
	// underlying state value the SPA reads is
	// jmap_states.internalize_status_state, surfaced via collectStateMap.
	EntityKindInternalizeStatus EntityKind = "internalize_status"
	// EntityKindExternalAccount is the synthetic kind that arms the push
	// flush when an external account moves between ok and refused (re #607).
	// ExternalAccountRef.ChangeEntityID describes how the row names the
	// account that became refused (re #604).
	EntityKindExternalAccount EntityKind = "external_account"
	// EntityKindSeenAddress is a `SeenAddress` row (REQ-MAIL-11e..m).
	// The feed carries (Kind, EntityID = SeenAddressID, ParentEntityID = 0, Op).
	// Clients that watch SeenAddress via EventSource observe their own
	// autocomplete-history mutations (seed-on-send, seed-on-receive,
	// auto-promotion, privacy purge).
	EntityKindSeenAddress EntityKind = "seen_address"
)

// ChangeOp is the operation kind on a StateChange row. Distinct from
// EntityKind so consumers can dispatch on (kind, op) pairs (e.g. only
// the email-created case warrants an FTS index pass).
type ChangeOp uint8

const (
	// ChangeOpUnknown is the zero value; it must never be persisted and
	// is returned only by uninitialized decoders.
	ChangeOpUnknown ChangeOp = iota
	// ChangeOpCreated signals a new entity (delivery, APPEND, JMAP set
	// create, mailbox create).
	ChangeOpCreated
	// ChangeOpUpdated signals a mutation to an existing entity (STORE,
	// rename, JMAP set update).
	ChangeOpUpdated
	// ChangeOpDestroyed signals deletion (EXPUNGE, JMAP destroy,
	// mailbox delete).
	ChangeOpDestroyed
)

// ChangeCause classifies a StateChange row by who drove the mutation.
// See REQ-EXTIMG-BG-INTERNAL-01 and
// docs/design/server/architecture/05-sync-and-state.md "Cause
// classification". The store backend stores cause as an open enum
// (TEXT) so additional values (e.g. 'replication', 'maintenance') can
// be added without a schema change.
type ChangeCause string

// ChangeCause values. Treat unset (empty string) as ChangeCauseUser.
const (
	// ChangeCauseUser is the default for any user-attributable
	// mutation: JMAP /set, IMAP STORE/EXPUNGE/APPEND/COPY/MOVE,
	// delivery, admin operations. JMAP /changes and EventSource react
	// to these.
	ChangeCauseUser ChangeCause = "user"
	// ChangeCauseBackground tags mutations driven by an in-process
	// background worker that rewrites stored bytes without changing
	// what the user can observe. v1 producer: extimg internalize-worker
	// (REQ-EXTIMG-BG-INTERNAL-15). JMAP /changes and EventSource
	// suppress these; IMAP IDLE / FETCH and the FTS / seen-address
	// indexers see them via ReadChangeFeedAll.
	ChangeCauseBackground ChangeCause = "background"
)

// StateChange is one entry in a principal's monotonic state-change feed.
// Consumers (IMAP IDLE, JMAP push, FTS worker) read ranges of this feed
// with ReadChangeFeed (cause = 'user' only) or ReadChangeFeedAll (every
// cause) to observe committed mutations.
//
// The row is intentionally datatype-agnostic. The triple (Kind,
// EntityID, ParentEntityID) names the affected entity; per-type sync
// auxiliaries (IMAP UID, MODSEQ for emails) live on the type's own
// tables and are joined in by the consumer when needed. This keeps the
// JMAP `Foo/changes` dispatch path uniform across types and lets new
// datatypes be added additively per
// docs/design/server/architecture/05-sync-and-state.md §Forward-compatibility.
type StateChange struct {
	// Seq is the principal-local monotonic sequence number. Strictly
	// increasing for a given PrincipalID; never reused after compaction.
	Seq ChangeSeq
	// PrincipalID is the owning principal.
	PrincipalID PrincipalID
	// Kind names the JMAP datatype of the affected entity (e.g.
	// EntityKindEmail). Consumers MUST dispatch on this string and
	// ignore kinds they do not handle.
	Kind EntityKind
	// EntityID is the opaque id of the affected entity within Kind's
	// namespace (e.g. a MessageID when Kind == EntityKindEmail, a
	// MailboxID when Kind == EntityKindMailbox).
	EntityID uint64
	// ParentEntityID is an optional containing-entity id used by some
	// kinds — for EntityKindEmail it carries the MailboxID so per-
	// mailbox IMAP IDLE filters can dispatch without a join. Zero when
	// the kind has no natural parent.
	ParentEntityID uint64
	// Op classifies the mutation (created / updated / destroyed).
	Op ChangeOp
	// Cause classifies who drove the mutation
	// (REQ-EXTIMG-BG-INTERNAL-01). Default ChangeCauseUser; the empty
	// string is treated as user. The JMAP /changes and EventSource
	// read paths filter on cause = 'user' so a background worker
	// rewrite does not provoke a /changes round-trip; IMAP IDLE / FTS
	// / seen-address read every cause via ReadChangeFeedAll.
	Cause ChangeCause
	// ProducedAt is the instant the mutation's transaction committed,
	// captured from the injected Clock (not the wall clock).
	ProducedAt time.Time
}

// OIDCProvider describes a configured external OIDC issuer usable for
// per-user federation (REQ-AUTH-50..58).
type OIDCProvider struct {
	// Name is the operator-chosen short identifier (e.g. "google").
	Name string
	// IssuerURL is the provider's OIDC issuer URL.
	IssuerURL string
	// ClientID is the OAuth2 client identifier.
	ClientID string
	// ClientSecretRef is an opaque reference to the secret (env, file, or
	// external KMS); the store never stores secret material inline.
	ClientSecretRef string
	// Scopes is the set of OAuth2 scopes requested at sign-in.
	Scopes []string
	// AutoProvision permits creating a local principal on first
	// successful federation (REQ-AUTH-56). Off by default; an operator
	// must opt in per provider. When false, a sign-in for a `sub` with
	// no existing link is refused.
	AutoProvision bool
	// AutoProvisionDomain is the local domain a principal auto-provisioned
	// by this provider is created under (REQ-AUTH-56). The principal's
	// local-part is taken from the verified `email` claim; the domain
	// always comes from this operator-configured field, never from the
	// claim, so an untrusted IdP cannot choose which local domain it
	// lands a new principal in. Required (and must name a registered
	// local domain) for AutoProvision to actually provision anything;
	// empty with AutoProvision true means "opted in but not yet
	// configured", which fails closed (auto-provisioning is refused,
	// not silently defaulted to some domain).
	AutoProvisionDomain string
	// AuthzTrusted gates claim-to-grant mapping (epic #188, REQ-AC-66).
	// Claim-mapping rules are inert for this provider until a
	// server:superadmin sets AuthzTrusted true; a provider usable for
	// login is not thereby usable to confer grants. Default false.
	AuthzTrusted bool
	// SecondFactor marks a provider whose sign-ins and step-up
	// confirmations count as a second factor (REQ-AUTH-44, REQ-AUTH-74):
	// they can elevate a session of the linked principal. Default false.
	SecondFactor bool
	// SecondFactorAMR lists the `amr` values (RFC 8176) that count when
	// SecondFactor is set. The ID token must carry at least one of them.
	SecondFactorAMR []string
	// CreatedAt is the insert instant.
	CreatedAt time.Time
}

// ClaimMappingRuleID identifies a claim-to-grant mapping rule.
type ClaimMappingRuleID uint64

// ClaimMappingRule maps one claim value on an OIDC provider onto a grant
// (epic #188, REQ-AC-60). A rule only takes effect when: its provider is
// AuthzTrusted (REQ-AC-66); Claim is on that provider's authorization-claim
// allowlist (REQ-AC-67); it does not target GrantResourceServer (REQ-AC-64);
// and its author still holds delegable authority over the target resource,
// re-checked at every evaluation (REQ-AC-68).
type ClaimMappingRule struct {
	ID ClaimMappingRuleID
	// ProviderName is the OIDCProvider.Name this rule belongs to.
	ProviderName string
	// Claim is the claim name to inspect, e.g. "groups" or "roles". Must
	// appear on the provider's allowlist to be consulted (REQ-AC-67).
	Claim string
	// MatchValue is the string the rule matches against Claim's value:
	// membership for an array-valued claim (e.g. groups contains
	// "list-x-admins"), equality for a scalar-valued claim.
	MatchValue string
	// ResourceKind / ResourceID / Level name the grant conferred when the
	// rule matches.
	ResourceKind GrantResourceKind
	ResourceID   string
	Level        GrantLevel
	// CreatedBy is the operator who authored the rule. Zero after the
	// author principal is deleted; an authorless rule is always inert
	// (REQ-AC-68).
	CreatedBy PrincipalID
	// CreatedAt is the insert instant.
	CreatedAt time.Time
}

// GrantDesired names a (resource, level) pair a reconciliation pass wants
// a subject to hold at some provenance. Used by ReconcileIdPGrants to
// describe the desired idp:<provider> grant set (REQ-AC-62).
type GrantDesired struct {
	ResourceKind GrantResourceKind
	ResourceID   string
	Level        GrantLevel
}

// OIDCLink associates a local Principal with an external OIDC identity,
// keyed by provider + subject.
type OIDCLink struct {
	// PrincipalID is the local principal.
	PrincipalID PrincipalID
	// ProviderName is the OIDCProvider.Name.
	ProviderName string
	// Subject is the provider's "sub" claim for this identity.
	Subject string
	// EmailAtProvider is the email the provider reported (for display and
	// audit); not used for routing.
	EmailAtProvider string
	// LinkedAt is the instant the link was established.
	LinkedAt time.Time
}

// APIKey is a long-lived token granting scoped API access to a Principal.
// Defined now for scheme stability; REST admin surface lands in a later wave.
type APIKey struct {
	// ID is the stable primary key.
	ID APIKeyID
	// PrincipalID is the owning principal.
	PrincipalID PrincipalID
	// Hash is the Argon2id / HMAC hash of the token. The plaintext token
	// is shown to the operator exactly once at creation time.
	Hash string
	// Name is the operator-supplied label for the key.
	Name string
	// CreatedAt is the insert instant.
	CreatedAt time.Time
	// LastUsedAt is the most recent successful authentication instant
	// using this key; zero value if never used.
	LastUsedAt time.Time
	// ScopeJSON is the JSON-encoded list of auth.Scope values the key
	// grants (REQ-AUTH-SCOPE-04). The store layer treats it as opaque
	// text; callers in internal/protoadmin and internal/admin parse +
	// validate the contents. The schema migration (0016) backfills
	// existing rows with '["admin"]' so legacy keys retain their
	// implicit pre-3.6 capability.
	ScopeJSON string
	// AllowedFromAddresses is the optional per-key allowlist of
	// sender addresses (REQ-SEND-30 / REQ-SEND-12).  When non-empty
	// the key may only send as one of these addresses.  The store
	// persists them as a JSON array; nil / empty means "no constraint".
	AllowedFromAddresses []string
	// AllowedFromDomains is the optional per-key allowlist of sender
	// domains (REQ-SEND-30).  When non-empty the from address must
	// belong to one of these domains.  Applied after AllowedFromAddresses.
	AllowedFromDomains []string
	// OneShot marks a key that is automatically deleted after its first
	// successful use as the Bearer credential for POST
	// /api/v1/principals/{pid}/totp/confirm (migration 0060, re #21).
	// Bootstrap and recovery keys carry this flag so they cannot be
	// reused after TOTP enrollment is complete (REQ-AUTH-44).
	OneShot bool
	// CreatedBy is the domain operator who made the key for another
	// account; zero for a key of the account itself or of a super-admin
	// (migration 0137). apikey.Authenticate refuses the key once that
	// operator no longer reaches the account.
	CreatedBy PrincipalID
	// ExpiresAt is the instant this key stops authenticating (migration
	// 0081, issue #199 OAuth2 native-client grant). Zero value means no
	// expiry -- the existing operator-issued and device-token rows never
	// set this field, matching their "revocation is the sole lifecycle
	// control" model. Short-lived OAuth2 access tokens (REQ-AND-AUTH-02,
	// 1-hour default) are the only rows that populate it; the Bearer
	// verification path in protojmap/protoadmin rejects a key whose
	// ExpiresAt is non-zero and in the past.
	ExpiresAt time.Time
	// IssuedByKey and IssuedBySession name the credential that asks for a
	// new key of its own account. InsertAPIKey returns ErrConflict when it
	// no longer exists, so a gain in rights leaves no key behind. Neither
	// is stored.
	IssuedByKey     APIKeyID
	IssuedBySession string
}

// OAuthClient is a DB-backed registry entry for the OAuth2
// authorization-code + PKCE grant's client_id (issue #199,
// REQ-AND-AUTH-01/02). Registering a row here is what
// GET/POST /oauth2/authorize and POST /oauth2/token accept as a known
// client_id; there is no compiled-in client list.
type OAuthClient struct {
	// ClientID is the operator-chosen client_id value the client
	// presents (e.g. "herold-android"). Primary key.
	ClientID string
	// Name is an operator-facing label; not used in any protocol
	// check.
	Name string
	// RedirectURIs is the exact set of URIs this client may register
	// at /oauth2/authorize (exact-match, plus the RFC 8252 §7.3
	// loopback-port exception applied by directory.ValidateRedirectURI).
	RedirectURIs []string
	// Scopes constrains the scope set granted to tokens issued to
	// this client. Empty means "the default end-user scope set"
	// (auth.AllEndUserScopes). This grant never issues an
	// admin-scoped token regardless of what a client's registered
	// scopes contain.
	Scopes []string
	// Public is true for a client incapable of holding a secret (RFC
	// 8252 "public client" -- the kind PKCE alone is designed to
	// secure). False marks a confidential client that must also
	// present its secret at the token endpoint.
	Public bool
	// ClientSecretHash is the SHA-256 hex digest of the client
	// secret plaintext, set only when Public is false. The plaintext
	// is returned exactly once, at creation time, and is never
	// stored or logged.
	ClientSecretHash string
	// CreatedAt is the insert instant.
	CreatedAt time.Time
}

// OAuthAuthCode is a single-use authorization code issued by
// GET/POST /oauth2/authorize (issue #199, REQ-AND-AUTH-01/02). It is
// exchanged exactly once at POST /oauth2/token for an access + refresh
// token pair; a second exchange attempt is a replay and, per RFC 6749
// §4.1.2, revokes every token descended from it (its FamilyID).
type OAuthAuthCode struct {
	// ID is the stable primary key.
	ID OAuthAuthCodeID
	// Hash is the SHA-256 hex digest of the plaintext code. The
	// plaintext is shown to the browser exactly once, in the redirect
	// back to RedirectURI.
	Hash string
	// ClientID is the OAuth2 client that requested the code
	// (directory.OAuthClient registry key).
	ClientID string
	// PrincipalID is the principal who authenticated at the login page.
	PrincipalID PrincipalID
	// RedirectURI is the exact redirect_uri supplied at the authorize
	// step. The token endpoint requires the redirect_uri parameter of
	// the exchange request to match this value byte-for-byte (RFC 6749
	// §4.1.3), preventing an authorization code minted for one redirect
	// target from being redeemed against another.
	RedirectURI string
	// CodeChallenge and CodeChallengeMethod are the PKCE parameters
	// (RFC 7636) captured at the authorize step; the token endpoint
	// requires the caller's code_verifier to satisfy CodeChallenge
	// under CodeChallengeMethod (S256 only -- REQ-AND-AUTH-02 mandates
	// PKCE and this deployment never accepts the "plain" method).
	CodeChallenge       string
	CodeChallengeMethod string
	// ScopeJSON is the JSON-encoded auth.Scope list the resulting
	// access/refresh token pair will carry.
	ScopeJSON string
	// FamilyID is the refresh-token rotation-chain identifier this
	// code's first token exchange establishes (directory assigns it at
	// issuance so a replayed code can revoke the whole chain even
	// though the code itself, not a refresh token, is being replayed).
	FamilyID string
	// CreatedAt is the issuance instant.
	CreatedAt time.Time
	// ExpiresAt is the short authorization-code TTL (RFC 6749
	// recommends 10 minutes maximum; this deployment uses 60 seconds).
	ExpiresAt time.Time
	// UsedAt is the instant the code was exchanged. Zero means unused.
	// A second exchange attempt (UsedAt already non-zero) is a replay.
	UsedAt time.Time
}

// OAuthRefreshToken is one node in a refresh-token rotation chain
// (issue #199, REQ-AND-AUTH-02). Every successful refresh mints a new
// row sharing FamilyID with its predecessor and marks the predecessor
// RotatedAt; presenting an already-rotated token again is a reuse
// signal (token theft or a lost race) that revokes every row sharing
// FamilyID (RevokeOAuthRefreshTokenFamily).
type OAuthRefreshToken struct {
	// ID is the stable primary key.
	ID OAuthRefreshTokenID
	// Hash is the SHA-256 hex digest of the plaintext refresh token.
	Hash string
	// FamilyID identifies the rotation chain. Assigned once, at the
	// authorization-code exchange that starts the chain, and carried
	// forward unchanged by every rotation.
	FamilyID string
	// PrincipalID is the owning principal.
	PrincipalID PrincipalID
	// ClientID is the OAuth2 client this token was issued to.
	ClientID string
	// ScopeJSON is the JSON-encoded auth.Scope list.
	ScopeJSON string
	// AccessKeyID is the api_keys row minted alongside this refresh
	// token (the short-lived access token handed back in the same
	// response). Zero when the access token has since been deleted
	// (family revocation, expiry cleanup). ON DELETE SET NULL: a
	// principal deletion cascades independently.
	AccessKeyID APIKeyID
	// CreatedAt is the mint instant.
	CreatedAt time.Time
	// ExpiresAt is the refresh-token absolute lifetime (REQ-AND-AUTH-02
	// default 30 days), independent of rotation.
	ExpiresAt time.Time
	// RotatedAt is set the instant this token is exchanged for its
	// successor. Zero means this is the current, presentable token in
	// the chain; non-zero means presenting it again is a replay.
	RotatedAt time.Time
	// RevokedAt is set when the whole family is revoked -- either by
	// reuse detection (a rotated token replayed) or an explicit
	// sign-out / session revocation. Zero means the family is live.
	RevokedAt time.Time
}

// ActorKind classifies the source of an audited action. The vocabulary
// is closed so forensic queries (`action by ActorSystem`) do not need to
// string-match freeform labels.
type ActorKind uint8

const (
	// ActorUnknown is the zero value. It must not be used by callers;
	// it appears only when a row predates the audit wiring or when the
	// code path neglected to classify — both are bugs.
	ActorUnknown ActorKind = iota
	// ActorPrincipal is a human user acting under their own principal.
	ActorPrincipal
	// ActorAPIKey is an automated client authenticated via an API key.
	ActorAPIKey
	// ActorSystem is an internal subsystem (scheduled jobs, migrations,
	// startup backfills). ActorID is the fixed string "system".
	ActorSystem
)

// AuditOutcome is the success/failure tag on an audit entry. Most
// mutations care about both outcomes; authentication failures land here
// the same way successes do (REQ-AUTH-62).
type AuditOutcome uint8

const (
	// OutcomeUnknown is the zero value and must not be persisted.
	OutcomeUnknown AuditOutcome = iota
	// OutcomeSuccess is the default for successful actions.
	OutcomeSuccess
	// OutcomeFailure tags a rejected or errored action.
	OutcomeFailure
)

// AuditLogEntry is one row in the append-only audit log (REQ-AUTH-62).
// Callers build the struct and hand it to Metadata.AppendAuditLog; the
// store fills ID and persists the value verbatim. Message MUST be
// pre-redacted (no plaintext passwords, tokens, or TOTP codes); the
// store treats it as opaque human-readable text.
type AuditLogEntry struct {
	// ID is the assigned primary key (populated by the store on append;
	// callers may leave it zero).
	ID AuditLogID
	// At is the event instant supplied by the injected clock. The store
	// uses this value verbatim so tests with a FakeClock are
	// deterministic.
	At time.Time
	// ActorKind classifies the actor (principal / API key / system).
	ActorKind ActorKind
	// ActorID is the actor's stable identifier: "<principal_id>" or
	// "<api_key_id>" or the literal "system". Freeform (string) rather
	// than typed because actors of different kinds collide in one column
	// and forensic reads need the raw token anyway.
	ActorID string
	// Action is the dotted action identifier, e.g. "principal.create",
	// "principal.delete", "totp.enroll", "oidc.link". Keep callers
	// namespaced per subsystem.
	Action string
	// Subject names the entity acted upon, formatted "kind:id" (e.g.
	// "principal:42", "domain:example.test"). Empty for actions that
	// target nothing in particular (admin login, system startup).
	Subject string
	// RemoteAddr is the originating IP for network actions; empty for
	// ActorSystem entries.
	RemoteAddr string
	// Outcome tags success / failure; FAILURE rows carry the reason in
	// Message.
	Outcome AuditOutcome
	// Message is the human-readable summary, already redacted. Secrets
	// MUST NOT appear here.
	Message string
	// Metadata carries typed key/value tags per action. Canonical keys
	// per subsystem live in the caller's package (e.g. directory's TOTP
	// path sets "method=totp", admin emits "target_email=..."). The
	// store serialises the map deterministically (sorted keys) to the
	// underlying column.
	Metadata map[string]string
	// Domain tags the entry with the mail domain it relates to, enabling
	// REQ-ADM-307 operator-scope filtering in ListAuditLog. Empty string
	// means the entry is not domain-specific (global admin actions such as
	// principal.create, cert.renew, etc.). Populated by callers that have
	// a natural domain context (e.g. queue operations, domain management).
	Domain string
}

// SessionRow is one row in the sessions table. Each row is keyed on
// session_id, which matches the CSRFToken embedded in the signed session
// cookie (authsession.Session.CSRFToken). The row holds per-session state
// that cannot live in the stateless HMAC-signed cookie payload.
//
// clientlog_telemetry_enabled is the resolved effective flag: the store
// computes it once at session creation (principal override ?? system default)
// and caches it here so the clientlog ingest handler can call
// TelemetryGate.IsEnabled(sessionID) without a principal lookup.
//
// clientlog_livetail_until is the expiry for admin live-tail mode
// (REQ-OPS-211 / REQ-ADM-232); nil means live-tail is inactive.
type SessionRow struct {
	// SessionID is the CSRF token from the signed session cookie. It is
	// opaque to the store and serves only as the lookup key.
	SessionID string
	// PrincipalID is the owning principal. Used for cascade-delete on
	// DeletePrincipal and for auditing.
	PrincipalID PrincipalID
	// CreatedAt is the instant the session row was inserted.
	CreatedAt time.Time
	// ExpiresAt is the session expiry deadline (matches the cookie TTL).
	// Expired rows are not automatically evicted by the store; a sweeper
	// goroutine or VACUUM handles that. Readers treat expired rows as
	// not-found.
	ExpiresAt time.Time
	// LastSeenAt is the timestamp of the most recent authenticated
	// request that resolved this session (REQ-AUTH-72). The session
	// resolver compares (now - LastSeenAt) against SessionConfig.IdleTTL
	// on every accepted request and rejects the session when the gap
	// exceeds the configured window. The same resolver path also bumps
	// LastSeenAt forward, sliding the idle deadline.
	LastSeenAt time.Time
	// UserAgent is the HTTP User-Agent header from the login request.
	// Set once at session creation; not updated on touch. Surfaced by
	// the session-list endpoint (REQ-AUTH-77, issue #80).
	UserAgent string
	// LastSeenIP is the client IP address of the most recent
	// authenticated request that resolved this session. Updated on every
	// touch alongside LastSeenAt. Surfaced by the session-list endpoint
	// (REQ-AUTH-77, issue #80).
	LastSeenIP string
	// ClientlogTelemetryEnabled is the effective resolved telemetry flag
	// at session creation / last refresh. Always non-nil (computed from
	// the principal's override and the system default passed by the
	// directory layer).
	ClientlogTelemetryEnabled bool
	// ClientlogLivetailUntil, when non-nil, marks the end of an active
	// admin live-tail session (REQ-OPS-211 / REQ-ADM-232). A nil value
	// means live-tail is inactive for this session.
	ClientlogLivetailUntil *time.Time
	// Tombstoned is true when revoked_at_us IS NOT NULL on the row.
	// A tombstoned session returns 401 {"type": "session_revoked"} on
	// the next authenticated request (REQ-AUTH-76, REQ-AUTH-77, issue #80).
	// The row remains in the DB until the EvictExpiredSessions sweep
	// removes it after the short tombstone TTL elapses.
	Tombstoned bool
}

// ElevationRow is one row in the session_elevations table. It records a
// successful TOTP step-up (or a TOTP-gated login) for a session and grants
// access to admin- and self-service-elevation-scoped endpoints while it is
// active (REQ-AUTH-74, issue #79, issue #225).
//
// The row is keyed on session_id (one elevation per session at a time).
// A subsequent step-up overwrites the row via ON CONFLICT so the window
// always starts fresh on re-elevation.  Deleting the parent sessions row
// (logout, idle expiry) cascades here automatically via the FK.
//
// The elevation is bounded by two independent deadlines (REQ-AUTH-74):
// IdleDeadline slides forward on every request that passes the
// active-elevation check (ExtendElevation), so a continuously active
// operator is never interrupted; AbsoluteDeadline is fixed at grant time
// and never extended, capping elevation lifetime regardless of activity.
// The elevation is active while now is before BOTH deadlines.
type ElevationRow struct {
	// Provider names the OIDC provider whose confirmation granted the
	// elevation; empty for a TOTP code (REQ-AUTH-83).
	Provider string
	// SessionID matches the CSRFToken / session_id in the sessions table.
	SessionID string
	// PrincipalID is the elevating principal (denormalised from the session
	// row for middleware convenience).
	PrincipalID PrincipalID
	// ElevatedAt is the instant the step-up (or TOTP-gated login) completed.
	ElevatedAt time.Time
	// IdleDeadline is the instant the elevation lapses absent further
	// elevated activity. Extended by ExtendElevation on every request that
	// passes the active-elevation check, clamped to never exceed
	// AbsoluteDeadline.
	IdleDeadline time.Time
	// AbsoluteDeadline is the instant the elevation unconditionally lapses,
	// set once at grant time (login or step-up) and never extended.
	AbsoluteDeadline time.Time
}

// APIKeyElevationRow is one row in the api_key_elevations table. It records
// a successful TOTP step-up (REQ-AUTH-74, REQ-AUTH-78, issue #357) for a
// Bearer-authenticated caller -- a device token or an OAuth2 access token --
// and grants access to self-service-elevation-scoped endpoints while it is
// active, mirroring ElevationRow's cookie-session model exactly.
//
// The row is keyed on api_key_id (one elevation per credential at a time).
// A subsequent step-up overwrites the row via ON CONFLICT so the window
// always starts fresh on re-elevation. Deleting the parent api_keys row
// (credential revocation) cascades here automatically via the FK -- a
// revoked device token or OAuth2 grant cannot leave a stray elevation
// behind.
//
// The elevation is bounded by the same two independent deadlines as
// ElevationRow: IdleDeadline slides forward on every request that passes
// the active-elevation check; AbsoluteDeadline is fixed at grant time. The
// elevation is active while now is before BOTH deadlines.
type APIKeyElevationRow struct {
	// APIKeyID is the api_keys row id that authenticated the
	// Bearer-authenticated caller (device token or OAuth2 access token).
	APIKeyID APIKeyID
	// PrincipalID is the elevating principal (denormalised from the
	// api_keys row for middleware convenience).
	PrincipalID PrincipalID
	// ElevatedAt is the instant the step-up completed.
	ElevatedAt time.Time
	// IdleDeadline is the instant the elevation lapses absent further
	// elevated activity.
	IdleDeadline time.Time
	// AbsoluteDeadline is the instant the elevation unconditionally lapses,
	// set once at grant time and never extended.
	AbsoluteDeadline time.Time
}

// AuditLogFilter narrows a ListAuditLog read. Unset (zero) fields are
// treated as "no constraint". Limit is capped at 1000 server-side
// regardless of caller input.
type AuditLogFilter struct {
	// PrincipalID, when non-zero, restricts results to entries whose
	// Subject is "principal:<id>" OR whose ActorKind == ActorPrincipal
	// with ActorID == "<id>". This covers both "actions by this user"
	// and "actions upon this user".
	PrincipalID PrincipalID
	// Action, when non-empty, matches the Action column exactly.
	Action string
	// ExcludeActions leaves out entries whose Action is one of these.
	ExcludeActions []string
	// Since, when non-zero, excludes rows with At < Since.
	Since time.Time
	// Until, when non-zero, excludes rows with At >= Until.
	Until time.Time
	// Limit caps the returned slice length. 0 means the default (1000).
	// Values above 1000 are silently lowered to 1000.
	Limit int
	// BeforeID is the keyset cursor: return rows with ID < BeforeID.
	// Callers paginate by setting BeforeID to the ID of the last row
	// from the previous page (which, with DESC ordering, is the oldest
	// row in that page).
	BeforeID AuditLogID
	// Domains, when non-nil, applies REQ-ADM-307 operator scope filtering:
	// nil = unrestricted (super-admin); non-nil empty = fail-closed (return
	// no rows); non-empty = restrict to rows whose Domain matches any entry.
	// Consumers MUST rely on this nil/non-nil distinction — never pass a nil
	// slice when fail-closed behavior is required.
	Domains []string
}

// A super-admin who can sign in has the flags of SuperAdminFlags and none of
// the others in SuperAdminMask. The store keeps at least one such account
// once there is one.
const (
	SuperAdminFlags = PrincipalFlagAdmin | PrincipalFlagSuperAdmin
	SuperAdminMask  = SuperAdminFlags | PrincipalFlagDisabled
)
