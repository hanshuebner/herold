package store

import (
	"bytes"
	"fmt"
	"strings"
	"time"
)

// -- IMAP import types (REQ-IMAP-IMP-02, -15..19, -34, -42, -70, -74) ---

// IMAPImportTLSMode encodes the TLS connection mode for an upstream
// IMAP account.
type IMAPImportTLSMode string

const (
	// IMAPImportTLSModeSTARTTLS requires a STARTTLS upgrade after the
	// plaintext connection handshake.
	IMAPImportTLSModeSTARTTLS IMAPImportTLSMode = "starttls"
	// IMAPImportTLSModeImplicit connects with TLS from the first byte
	// (port 993 / IMAPS).
	IMAPImportTLSModeImplicit IMAPImportTLSMode = "implicit"
)

// IMAPImportAuthMethod encodes the credential type for an upstream
// IMAP account.
type IMAPImportAuthMethod string

const (
	// IMAPImportAuthMethodPassword is a plaintext password (cpanel /
	// bare-IMAP flow). REQ-IMAP-IMP-04.
	IMAPImportAuthMethodPassword IMAPImportAuthMethod = "password"
	// IMAPImportAuthMethodAppPassword is an app-specific password
	// (fastmail / gmail-with-2FA flow). REQ-IMAP-IMP-04.
	IMAPImportAuthMethodAppPassword IMAPImportAuthMethod = "app_password"
	// IMAPImportAuthMethodXOAuth2 is the OAuth2 XOAUTH2 SASL mechanism
	// (gmail / microsoft). REQ-IMAP-IMP-03.
	IMAPImportAuthMethodXOAuth2 IMAPImportAuthMethod = "xoauth2"
)

// IMAPImportAccountState is the lifecycle state of an upstream account
// worker.
type IMAPImportAccountState string

const (
	// IMAPImportAccountStateEnabled is "worker should be running".
	IMAPImportAccountStateEnabled IMAPImportAccountState = "enabled"
	// IMAPImportAccountStateDisabled is "worker stopped by user request".
	IMAPImportAccountStateDisabled IMAPImportAccountState = "disabled"
	// IMAPImportAccountStateErrored is "worker hit M consecutive failures
	// and has given up; user must re-enable" (REQ-IMAP-IMP-25).
	IMAPImportAccountStateErrored IMAPImportAccountState = "errored"
	// IMAPImportAccountStateMigrating is the complete-migration cutover in
	// progress: the worker forces the backfill floor to "all" and runs a
	// one-shot complete backfill, with authority already transferred to
	// herold (the upstream-authoritative overwrite of REQ-IMAP-IMP-42 no
	// longer applies). Entered from enabled; advances to migrated on
	// completion (REQ-IMAP-IMP-90/91/92). A worker is launched for this
	// state at boot so a restart resumes the cutover (REQ-IMAP-IMP-94).
	IMAPImportAccountStateMigrating IMAPImportAccountState = "migrating"
	// IMAPImportAccountStateMigrated is the terminal cutover state: herold
	// is authoritative for the mirrored mail and no further upstream I/O
	// occurs. The account row, cursors, and message_state are retained for
	// provenance. May be re-opened to enabled by explicit user action
	// (REQ-IMAP-IMP-93/95).
	IMAPImportAccountStateMigrated IMAPImportAccountState = "migrated"
)

// IMAPImportSyncedFlags is a small bitfield that records the \Seen /
// \Flagged upstream state at the last sync (REQ-IMAP-IMP-34 /
// REQ-IMAP-IMP-42). Stored as an INTEGER column in both backends.
type IMAPImportSyncedFlags int32

const (
	// IMAPImportFlagSeen corresponds to the IMAP \Seen flag.
	IMAPImportFlagSeen IMAPImportSyncedFlags = 1 << iota
	// IMAPImportFlagFlagged corresponds to the IMAP \Flagged flag.
	IMAPImportFlagFlagged
	// IMAPImportFlagDeletionPending records that the upstream copy is flagged
	// \Deleted and its removal waits for the message to reach the account's
	// owner (re #644).
	IMAPImportFlagDeletionPending
)

// HasSeen reports whether the \Seen flag is set.
func (f IMAPImportSyncedFlags) HasSeen() bool { return f&IMAPImportFlagSeen != 0 }

// HasFlagged reports whether the \Flagged flag is set.
func (f IMAPImportSyncedFlags) HasFlagged() bool { return f&IMAPImportFlagFlagged != 0 }

// IMAPImportAccount is one row in the imapimport_account table. It
// carries the non-secret configuration for one upstream IMAP account
// plus a single sealed credential column (REQ-IMAP-IMP-02, decision 2).
//
// The non-secret/secret split mirrors store.IdentitySubmission.
type IMAPImportAccount struct {
	// ID is the opaque string primary key (32-hex UUID-shaped, generated
	// by the store on create).
	ID string
	// IdentityID is the owning JMAP Identity (decision 10,
	// REQ-IMAP-IMP-01/02). Empty for legacy principal-scoped rows that
	// predate the per-identity re-scope. Deleting the Identity cascades
	// to this row. An import account is 0-or-1 per identity (enforced by a
	// partial unique index).
	IdentityID string
	// PrincipalID is the owning principal, denormalised from the identity
	// for query convenience and the worker-pool fan-out (REQ-IMAP-IMP-02).
	PrincipalID PrincipalID
	// AccountName is the operator/user-visible label.
	AccountName string
	// Host is the upstream IMAP server hostname.
	Host string
	// Port is the upstream port (typically 993 for implicit, 143 for
	// starttls).
	Port int
	// TLSMode is the connection TLS strategy.
	TLSMode IMAPImportTLSMode
	// Username is the IMAP LOGIN / AUTHENTICATE username.
	Username string
	// AuthMethod encodes the credential type.
	AuthMethod IMAPImportAuthMethod
	// BackfillFloorDate is the optional floor for the initial historical
	// backfill (REQ-IMAP-IMP-15..16). nil means "all" (no floor).
	BackfillFloorDate *time.Time
	// CredentialCT is the AEAD-sealed credential (password / app-password /
	// OAuth refresh token) produced by internal/secrets.Seal. It carries
	// the "v1:" prefix (REQ-IMAP-IMP-70 / ValidateIMAPImportCredentialCT).
	CredentialCT []byte
	// OAuthProvider names the [imap_import.oauth.<provider>] entry whose
	// consent flow issued the refresh token in CredentialCT. Empty when no
	// consent flow has run for this account.
	OAuthProvider string
	// ErroredMigrating marks an errored account that was migrating when it
	// errored. Maintained by the store's state writes.
	ErroredMigrating bool
	// State is the worker lifecycle state.
	State IMAPImportAccountState
	// LastSuccessAt is the most recent instant the worker completed a
	// fetch round successfully. nil when the account has never connected.
	LastSuccessAt *time.Time
	// LastError is the most recent connection or sync error string. Empty
	// when State == enabled and no errors have occurred.
	LastError string
	// DeletePropagates controls whether herold-side message destroys are
	// propagated upstream via IMAP EXPUNGE (REQ-IMAP-IMP-44). Default
	// true.
	DeletePropagates bool
	// ProvenanceMailboxID is the cached id of this account's provenance
	// label (REQ-IMAP-IMP-100..101): a normal herold Mailbox (no role)
	// created when the account is first enabled and named from
	// AccountName. Every ingested message gets an extra membership in it.
	// Zero until the worker first enables the account and creates the
	// label.
	ProvenanceMailboxID MailboxID
	// DebugLog, when true, raises per-worker verbosity: the worker emits
	// fine-grained operational events (connection lifecycle, IDLE arm/wake,
	// sync round counts, NOOP poll ticks) into the system_events ring-buffer
	// tagged with the account ID as actor_id. Toggled at runtime via the
	// admin PATCH endpoint without a herold restart (re #138).
	DebugLog bool
	// ExcludedFolders lists upstream folder names (verbatim, case-sensitive,
	// matching the folder-map convention) that the worker never syncs: no
	// cursor row and no message_state rows are created for them, and any
	// mail already mirrored from a folder before it was excluded is left in
	// place (exclusion is forward-only, mirroring REQ-IMAP-IMP-19's
	// raise-horizon no-op). Lets a user opt an upstream folder such as a
	// spam-only mailbox out of import entirely (re #303/#305).
	ExcludedFolders []string
	// OwnAddresses is an operator-configured list of extra addresses the
	// upstream mailbox is known to accept mail at that herold cannot
	// derive from the account's owning Identity (re #396, third round):
	// a shared organisational mailbox's info@ or vorstand@ alias, for
	// example. Set via the admin REST API or `herold imapimport
	// own-addresses set`. Folded into spam.ResolveOwnAddresses alongside
	// LearnedAddresses so the recipient_not_own spam signal
	// (internal/spam/classifier.go) does not fire on mail to one of
	// these addresses.
	OwnAddresses []string
	// LearnedAddresses is the set of addresses herold has observed in
	// the Delivered-To/X-Original-To headers of messages this account
	// has imported (re #396, third round): the same evidence
	// OwnAddresses records manually, discovered automatically. Populated
	// incrementally on each fresh ingest and, once per account, by a
	// startup backfill pass over already-imported mail
	// (internal/imapimport/ownaddresses.go). Nil until the first
	// learning pass runs for this account -- see AddressesLearnedAt and
	// OwnAddressesComplete.
	LearnedAddresses []string
	// AddressesLearnedAt is the instant the learning pass (incremental
	// or backfill) last wrote LearnedAddresses, or nil if it has never
	// run for this account. A non-nil value marks this account's
	// own-address set "known complete" for OwnAddressesComplete
	// regardless of whether LearnedAddresses ended up empty -- "we
	// looked and found nothing more" is a complete answer; "we have
	// never looked" is not.
	AddressesLearnedAt *time.Time
	// CreatedAt / UpdatedAt are the row lifecycle timestamps.
	CreatedAt time.Time
	UpdatedAt time.Time
	// RefusedSince is when the upstream or OAuth provider began refusing the
	// sign-in; zero otherwise. Independent of State. Read-only: written by
	// SetExternalAccountRefused.
	RefusedSince time.Time
}

// OwnAddressesComplete reports whether this account's own-address set is
// known complete for spam.Classifier's decisive-signal resolution (re
// #396, third round): true once an operator has configured at least one
// extra address (OwnAddresses) or the learning pass has run at least
// once for this account (AddressesLearnedAt non-nil), even if it found
// nothing. False means the account's upstream may accept mail at
// addresses herold has not yet discovered, so a message's
// recipient_not_own fact must never, by itself or combined with another
// signal, resolve a Ham verdict to Spam for this account.
func (a IMAPImportAccount) OwnAddressesComplete() bool {
	return len(a.OwnAddresses) > 0 || a.AddressesLearnedAt != nil
}

// NormalizeOwnAddresses lower-cases, trims, and deduplicates an
// operator-supplied own-address list (re #396, third round), rejecting
// any entry that does not look like an email address (contains no "@"
// after trimming). Order of first occurrence is preserved. Shared by the
// admin REST handler (internal/protoadmin/imap_import.go) and the
// `herold imapimport own-addresses set` CLI so both apply the same
// validation.
func NormalizeOwnAddresses(in []string) ([]string, error) {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, a := range in {
		trimmed := strings.ToLower(strings.TrimSpace(a))
		if trimmed == "" {
			return nil, fmt.Errorf("own_addresses entries must not be empty")
		}
		if !strings.Contains(trimmed, "@") {
			return nil, fmt.Errorf("own_addresses entry %q does not look like an email address", a)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out, nil
}

// IMAPImportAccountCreate carries the fields needed to create a new
// imapimport_account row. CredentialCT must carry the "v1:" prefix
// (validated by CreateIMAPImportAccount before insert).
type IMAPImportAccountCreate struct {
	// IdentityID is the owning JMAP Identity (decision 10). Optional: when
	// empty the row is principal-scoped only. When set it must reference an
	// existing jmap_identities row owned by PrincipalID; the store enforces
	// 0-or-1 per identity and returns ErrConflict on a duplicate.
	IdentityID        string
	PrincipalID       PrincipalID
	AccountName       string
	Host              string
	Port              int
	TLSMode           IMAPImportTLSMode
	Username          string
	AuthMethod        IMAPImportAuthMethod
	BackfillFloorDate *time.Time
	CredentialCT      []byte
	// State defaults to IMAPImportAccountStateEnabled when zero-valued.
	State            IMAPImportAccountState
	DeletePropagates bool
	// ExcludedFolders is the initial no-sync folder list (see
	// IMAPImportAccount.ExcludedFolders). Nil/empty means none.
	ExcludedFolders []string
	// OwnAddresses is the initial configured own-address list (see
	// IMAPImportAccount.OwnAddresses, re #396, third round). Nil/empty
	// means none.
	OwnAddresses []string
}

// IMAPImportAccountUpdate carries the fields that may be changed on an
// existing account row. CredentialCT, if non-nil, replaces the stored
// ciphertext and is re-validated before the write.
type IMAPImportAccountUpdate struct {
	// ID is the account to update (required).
	ID string
	// PrincipalID scopes the update to the owning principal (required).
	// The store rejects updates where the stored principal_id does not
	// match, returning ErrNotFound.
	PrincipalID PrincipalID
	// IdentityID is the owning JMAP Identity (decision 10). Carried so a
	// re-home (domain cutover) can move an account between identities; the
	// JMAP/admin patch paths preserve the existing value.
	IdentityID        string
	AccountName       string
	Host              string
	Port              int
	TLSMode           IMAPImportTLSMode
	Username          string
	AuthMethod        IMAPImportAuthMethod
	BackfillFloorDate *time.Time
	// CredentialCT, when non-nil, replaces the sealed credential. Must
	// carry the "v1:" prefix.
	CredentialCT     []byte
	State            IMAPImportAccountState
	DeletePropagates bool
	// DebugLog, when non-nil, replaces the stored debug-log flag.
	// nil means "preserve existing".
	DebugLog *bool
	// ExcludedFolders replaces the stored no-sync folder list (see
	// IMAPImportAccount.ExcludedFolders). Always written (nil/empty clears
	// it), matching the other plain-value fields on this struct.
	ExcludedFolders []string
	// OwnAddresses replaces the stored configured own-address list (see
	// IMAPImportAccount.OwnAddresses, re #396, third round). Always
	// written (nil/empty clears it), matching ExcludedFolders. Never
	// touches LearnedAddresses/AddressesLearnedAt -- those are updated
	// only via SetIMAPImportLearnedAddresses.
	OwnAddresses []string
}

// IMAPImportFolderMapEntry is one row in the imapimport_folder_map
// table: a mapping from one upstream IMAP folder name to a herold
// mailbox name for a given account (REQ-IMAP-IMP-10).
type IMAPImportFolderMapEntry struct {
	// AccountID is the owning imapimport_account.id.
	AccountID string
	// UpstreamFolder is the upstream IMAP folder name (verbatim,
	// case-sensitive as the upstream presents it).
	UpstreamFolder string
	// HeroldMailboxName is the herold mailbox to mirror messages into.
	HeroldMailboxName string
}

// IMAPImportFolderCursor tracks the IMAP synchronisation state for one
// (account, folder) pair. All cursor fields are read back from the
// upstream mailbox on every connect; durable persistence lets the worker
// resume incrementally after a restart (REQ-IMAP-IMP-74).
type IMAPImportFolderCursor struct {
	// AccountID is the owning imapimport_account.id.
	AccountID string
	// UpstreamFolder is the upstream IMAP folder name.
	UpstreamFolder string
	// UIDValidity is the IMAP UIDVALIDITY value. On mismatch the worker
	// forces a re-sync (REQ-IMAP-IMP-35).
	UIDValidity uint64
	// UIDNext is the last-known UIDNEXT from the upstream SELECT response.
	UIDNext uint64
	// LowWaterUID is the lowest UID fetched so far (the backfill floor
	// cursor, REQ-IMAP-IMP-17). Zero means the backfill has not started.
	LowWaterUID uint64
	// HighWaterUID is the highest UID fully synced forward.
	HighWaterUID uint64
	// HighestModSeq is the CONDSTORE HIGHESTMODSEQ at the last sync
	// (REQ-IMAP-IMP-24). Zero when the upstream does not advertise
	// CONDSTORE.
	HighestModSeq uint64
}

// IMAPImportMessageState maps one upstream (account, folder, UID)
// triple to the corresponding herold-side message and records the flags
// at the time of the last sync for conflict resolution
// (REQ-IMAP-IMP-34 / REQ-IMAP-IMP-42).
type IMAPImportMessageState struct {
	// AccountID is the owning imapimport_account.id.
	AccountID string
	// UpstreamFolder is the upstream IMAP folder name.
	UpstreamFolder string
	// UpstreamUID is the IMAP UID of the message in UpstreamFolder.
	UpstreamUID uint32
	// HeroldMessageID is the store MessageID of the mirrored message.
	HeroldMessageID MessageID
	// HeroldMailboxID is the store MailboxID into which the message was
	// actually placed.
	HeroldMailboxID MailboxID
	// MappedMailboxID is the store MailboxID that UpstreamFolder maps to,
	// independent of where the message was actually placed
	// (HeroldMailboxID). The two diverge only when spam classification
	// redirected a fresh INBOX-mapped insert to Junk (REQ-FILT-02, issue
	// #300): MappedMailboxID keeps the folder's nominal INBOX mapping so
	// an upstream \Deleted later seen in that same folder
	// (removeMessageStateMembership, issue #319) knows there is no
	// mapped-mailbox membership to remove and leaves herold's own Junk
	// placement alone. Zero means "not recorded" (rows written before
	// this column, and every writer that has not diverged): callers
	// treat zero as equal to HeroldMailboxID, i.e. non-divergent.
	MappedMailboxID MailboxID
	// LastSyncedFlags is the snapshot of \Seen / \Flagged at the time of
	// the last successful sync. Used as the "base" in upstream-authoritative
	// three-way conflict resolution (REQ-IMAP-IMP-42).
	LastSyncedFlags IMAPImportSyncedFlags
	// CopiedMessageID is the durable "already copied into a sub-account"
	// marker written by Metadata.CopyImportedMessageToSubAccount
	// (REQ-IMAP-IMP-103/106 dedup-safe copy, issue #227). Zero means not
	// copied. The ordinary UpsertIMAPImportMessageState never writes
	// this column, so a live worker's routine flag-sync upserts cannot
	// clobber it.
	CopiedMessageID MessageID
	// UpstreamMessageID is the normalised Message-ID (no angle brackets) of
	// the upstream message this row was created from, and UpstreamSize its
	// RFC822 size (migration 0121, issue #561). Write-back expunges the
	// upstream message at (UpstreamFolder, UpstreamUID) only when it matches
	// both. Empty / zero mean "identity not recorded" (rows written before
	// the migration, and upstream messages without a Message-ID): such a row
	// is never expunged through.
	UpstreamMessageID string
	UpstreamSize      int64
}

// ValidateIMAPImportCredentialCT returns an error when ct is non-nil
// but does not carry the "v1:" sealed-ciphertext prefix produced by
// internal/secrets.Seal. Nil / empty ct is allowed (the field is absent
// for this call). Mirrors ValidateIdentitySubmissionCTs.
//
// REQ-IMAP-IMP-70.
func ValidateIMAPImportCredentialCT(ct []byte) error {
	if len(ct) == 0 {
		return nil
	}
	if !bytes.HasPrefix(ct, v1CTPrefix) {
		return fmt.Errorf("%w: imapimport_account: credential_ct does not look like a sealed ciphertext (missing v1: prefix); refusing to store",
			ErrInvalidArgument)
	}
	return nil
}

// ParseBackfillHorizon converts the backfillHorizon string to an absolute
// floor date pointer (nil means "all" — no floor) using now as the
// reference time for relative forms. It is the single authoritative
// implementation used by both the admin REST handlers and the JMAP
// IMAPImport/set path. (REQ-IMAP-IMP-15, -16.)
//
// Accepted forms:
//   - "all"             — no floor; returns (nil, nil).
//   - "30d"/"90d"/"1y"  — relative durations; resolved to an absolute
//     truncated-to-midnight UTC date at now-duration.
//   - "YYYY-MM-DD"      — absolute date; parsed and returned UTC.
//
// Any other value returns a descriptive error.
func ParseBackfillHorizon(s string, now time.Time) (*time.Time, error) {
	if s == "all" {
		return nil, nil
	}
	// Relative forms: strings ending in "d" or "y".
	if strings.HasSuffix(s, "d") || strings.HasSuffix(s, "y") {
		var dur time.Duration
		switch s {
		case "30d":
			dur = 30 * 24 * time.Hour
		case "90d":
			dur = 90 * 24 * time.Hour
		case "180d":
			dur = 180 * 24 * time.Hour
		case "365d", "1y":
			dur = 365 * 24 * time.Hour
		case "2y":
			dur = 2 * 365 * 24 * time.Hour
		default:
			// Unrecognised relative token; fall through to absolute parse below.
			goto parseAbsolute
		}
		t := now.Add(-dur).UTC().Truncate(24 * time.Hour)
		return &t, nil
	}
parseAbsolute:
	// Absolute date "YYYY-MM-DD".
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return nil, fmt.Errorf(
			"backfill_horizon must be %q, a relative form (30d/90d/1y), or an absolute date (YYYY-MM-DD); got %q",
			"all", s)
	}
	t = t.UTC()
	return &t, nil
}
