package backup

// Row types describing one record per backed-up table. The shape
// mirrors the SQL columns in internal/storesqlite/migrations and
// internal/storepg/migrations exactly — the migrations are
// intentionally isomorphic so dump and restore can move rows
// row-for-row across backends without translation.
//
// JSON tags use snake_case to match the SQL column names so an
// operator inspecting the JSONL with jq sees the same field names as
// in the schema.
//
// Every nullable column is modelled with a pointer so the JSONL
// distinguishes "absent" from "zero-valued" — important for
// expires_at_us, idempotency_key, granted_by (grants), and
// order_id (acme_certs). Boolean columns are stored as bool;
// callers translate to/from the backend's native representation.
//
// BLOB / BYTEA columns serialise as base64 strings; encoding/json's
// default []byte handling does this automatically.

type DomainRow struct {
	Name        string `json:"name"`
	IsLocal     bool   `json:"is_local"`
	CreatedAtUs int64  `json:"created_at_us"`
}

type PrincipalRow struct {
	ID             int64  `json:"id"`
	Kind           int64  `json:"kind"`
	CanonicalEmail string `json:"canonical_email"`
	DisplayName    string `json:"display_name"`
	PasswordHash   string `json:"password_hash"`
	TOTPSecret     []byte `json:"totp_secret,omitempty"`
	QuotaBytes     int64  `json:"quota_bytes"`
	Flags          int64  `json:"flags"`
	// SeenAddressesEnabled is the migration-0031 flag controlling whether
	// the server seeds SeenAddress rows for this principal (REQ-SET-15).
	// Default true; stored as 1/0 in SQLite, boolean in Postgres.
	SeenAddressesEnabled bool  `json:"seen_addresses_enabled"`
	UsedBytes            int64 `json:"used_bytes"`
	CreatedAtUs          int64 `json:"created_at_us"`
	UpdatedAtUs          int64 `json:"updated_at_us"`
	// Avatar / X-Face columns added in migration 0036 (REQ-SET-03b /
	// REQ-MAIL-44). The default Identity is synthesised from this row.
	// nullable:"true" — the DB column is TEXT (NULLable); empty Go string = SQL NULL.
	AvatarBlobHash string `json:"avatar_blob_hash,omitempty" nullable:"true"`
	AvatarBlobSize int64  `json:"avatar_blob_size,omitempty"`
	XFaceEnabled   bool   `json:"xface_enabled,omitempty"`
	// ParentPrincipalID is the migration-0097 sub-account substrate
	// (issue #227, REQ-SUBACCT-01): non-nil only for a sub-principal
	// (Kind == PrincipalKindSubAccount), naming its owning parent.
	ParentPrincipalID *int64 `json:"parent_principal_id,omitempty" nullable:"true"`
	// ClientlogTelemetryEnabled is the migration-0038 per-user client-log
	// telemetry opt-out (REQ-OPS-208, REQ-CLOG-06): nil means "use the
	// system default", explicit true/false overrides it. Losing this on
	// restore would silently revert a user's opt-out back to the system
	// default.
	ClientlogTelemetryEnabled *bool `json:"clientlog_telemetry_enabled,omitempty"`
}

// GrantRow mirrors the grants table introduced in migration 0079 (epic #182,
// REQ-AC-01..05). subject_id is polymorphic (no FK) and granted_by FKs
// principals(id) ON DELETE SET NULL, so it is restored after principals.
// GrantedBy and LastAssertedAtUs are nullable and modelled as pointers.
type GrantRow struct {
	ID               int64  `json:"id"`
	SubjectKind      string `json:"subject_kind"`
	SubjectID        int64  `json:"subject_id"`
	ResourceKind     string `json:"resource_kind"`
	ResourceID       string `json:"resource_id"`
	Level            string `json:"level"`
	Provenance       string `json:"provenance"`
	GrantedBy        *int64 `json:"granted_by,omitempty"`
	GrantedAtUs      int64  `json:"granted_at_us"`
	LastAssertedAtUs *int64 `json:"last_asserted_at_us,omitempty"`
}

type OIDCProviderRow struct {
	Name            string `json:"name"`
	IssuerURL       string `json:"issuer_url"`
	ClientID        string `json:"client_id"`
	ClientSecretRef string `json:"client_secret_ref"`
	ScopesCSV       string `json:"scopes_csv"`
	AutoProvision   bool   `json:"auto_provision"`
	// AutoProvisionDomain is the migration-0091 local domain a principal
	// auto-provisioned by this provider is created under (issue #230,
	// REQ-AUTH-56). Empty for pre-migration rows and for providers that
	// have not opted into auto-provisioning.
	AutoProvisionDomain string `json:"auto_provision_domain"`
	// AuthzTrusted is the migration-0083 claim-mapping trust gate
	// (epic #188, REQ-AC-66). Default false for pre-migration rows.
	AuthzTrusted bool `json:"authz_trusted"`
	// SecondFactor / SecondFactorAMR are the migration-0131 "counts as
	// second factor" setting and its accepted amr values (issue #628).
	// False and empty for rows from earlier bundles.
	SecondFactor    bool   `json:"second_factor"`
	SecondFactorAMR string `json:"second_factor_amr"`
	CreatedAtUs     int64  `json:"created_at_us"`
}

// OIDCClaimAllowlistRow mirrors the oidc_claim_allowlist table introduced
// in migration 0083 (epic #188, REQ-AC-67). FK to oidc_providers(name)
// ON DELETE CASCADE; restored after oidc_providers.
type OIDCClaimAllowlistRow struct {
	ProviderName string `json:"provider_name"`
	Claim        string `json:"claim"`
}

// OIDCClaimMappingRuleRow mirrors the oidc_claim_mapping_rules table
// introduced in migration 0083 (epic #188, REQ-AC-60). FK to
// oidc_providers(name) ON DELETE CASCADE; created_by FKs principals(id)
// ON DELETE SET NULL and is nullable (an authorless rule is always inert,
// REQ-AC-68).
type OIDCClaimMappingRuleRow struct {
	ID           int64  `json:"id"`
	ProviderName string `json:"provider_name"`
	Claim        string `json:"claim"`
	MatchValue   string `json:"match_value"`
	ResourceKind string `json:"resource_kind"`
	ResourceID   string `json:"resource_id"`
	Level        string `json:"level"`
	CreatedBy    *int64 `json:"created_by,omitempty"`
	CreatedAtUs  int64  `json:"created_at_us"`
}

type OIDCLinkRow struct {
	PrincipalID     int64  `json:"principal_id"`
	ProviderName    string `json:"provider_name"`
	Subject         string `json:"subject"`
	EmailAtProvider string `json:"email_at_provider"`
	LinkedAtUs      int64  `json:"linked_at_us"`
}

type APIKeyRow struct {
	ID           int64  `json:"id"`
	PrincipalID  int64  `json:"principal_id"`
	Hash         string `json:"hash"`
	Name         string `json:"name"`
	CreatedAtUs  int64  `json:"created_at_us"`
	LastUsedAtUs int64  `json:"last_used_at_us"`
	// ScopeJSON is the migration-0016 closed-enum scope set the key
	// grants (REQ-AUTH-SCOPE-04). Backup/restore round-trip preserves
	// the operator-set capability so a restored key keeps the same
	// scope it had at backup time.
	// default tag: a backup taken before migration 0016 carries no scope_json;
	// restore inserts the admin sentinel so the legacy capability is preserved.
	ScopeJSON string `json:"scope_json,omitempty" default:"[\"admin\"]"`
	CreatedBy int64  `json:"created_by,omitempty"`
	// AllowedFromAddressesJSON and AllowedFromDomainsJSON are the
	// migration-0021 per-key sender allowlists (REQ-SEND-12 /
	// REQ-SEND-30). Stored as JSON text arrays. Empty string is
	// equivalent to '[]' (no constraint).
	AllowedFromAddressesJSON string `json:"allowed_from_addresses_json,omitempty" default:"[]"`
	AllowedFromDomainsJSON   string `json:"allowed_from_domains_json,omitempty" default:"[]"`
	// OneShot is the migration-0060 flag that causes the key to be
	// automatically deleted after the first successful TOTP confirm
	// (re #21, REQ-AUTH-44). False (0) for all pre-migration rows.
	OneShot bool `json:"one_shot"`
	// ExpiresAtUs is the migration-0082 nullable expiry (issue #199).
	// NULL for every pre-migration row and for operator-issued /
	// device-token keys, which never expire on their own; populated
	// only for short-lived OAuth2 access tokens.
	ExpiresAtUs *int64 `json:"expires_at_us,omitempty"`
}

type AliasRow struct {
	ID        int64  `json:"id"`
	LocalPart string `json:"local_part"`
	Domain    string `json:"domain"`
	// TargetPrincipal and TargetAddress are mutually exclusive
	// (migration 0080, issue #181): an internal-target alias carries
	// TargetPrincipal, an external-target alias carries TargetAddress.
	// Pre-migration rows always carry TargetPrincipal.
	TargetPrincipal *int64  `json:"target_principal,omitempty"`
	TargetAddress   *string `json:"target_address,omitempty"`
	ExpiresAtUs     *int64  `json:"expires_at_us,omitempty"`
	CreatedAtUs     int64   `json:"created_at_us"`
}

type SieveScriptRow struct {
	PrincipalID int64  `json:"principal_id"`
	Script      string `json:"script"`
	UpdatedAtUs int64  `json:"updated_at_us"`
	// UserScript is the migration-0026 user-written Sieve script half
	// (Wave 3.15 REQ-FLT-01..31). Empty string means no user script.
	UserScript string `json:"user_script,omitempty"`
}

// ManagedRuleRow mirrors one row of the managed_rules table introduced
// in migration 0026 (Wave 3.15, REQ-FLT-01..31). Each row is one
// structured filter rule for a principal; the effective Sieve preamble
// is compiled from all enabled rules.
type ManagedRuleRow struct {
	ID             int64  `json:"id"`
	PrincipalID    int64  `json:"principal_id"`
	Name           string `json:"name"`
	Enabled        bool   `json:"enabled"`
	SortOrder      int64  `json:"sort_order"`
	ConditionsJSON string `json:"conditions_json"`
	ActionsJSON    string `json:"actions_json"`
	CreatedAtUs    int64  `json:"created_at_us"`
	UpdatedAtUs    int64  `json:"updated_at_us"`
}

// CategorisationConfigRow mirrors store.CategorisationConfig and the
// jmap_categorisation_config table introduced in migration 0009
// (REQ-FILT-200..221). Endpoint, Model, and APIKeyEnv are nullable in
// SQL so each can be modelled with a pointer; the categoriser falls
// back to operator defaults when these are unset.
type CategorisationConfigRow struct {
	PrincipalID     int64   `json:"principal_id"`
	Prompt          string  `json:"prompt"`
	CategorySetJSON []byte  `json:"category_set_json,omitempty"`
	EndpointURL     *string `json:"endpoint_url,omitempty"`
	Model           *string `json:"model,omitempty"`
	APIKeyEnv       *string `json:"api_key_env,omitempty"`
	TimeoutSec      int64   `json:"timeout_sec"`
	Enabled         bool    `json:"enabled"`
	UpdatedAtUs     int64   `json:"updated_at_us"`
	// Guardrail is the migration-0027 operator-set classifier guardrail
	// text (REQ-FILT-67), orthogonal to Prompt.
	Guardrail string `json:"guardrail"`
	// DerivedCategoriesJSON is the migration-0028 server-persisted list of
	// category names from the most recent successful classification
	// (REQ-FILT-217): the suite renders tabs from this without waiting for
	// the next delivery. NULL means no successful classification since the
	// last prompt change, distinct from an empty list.
	DerivedCategoriesJSON *string `json:"derived_categories_json,omitempty"`
	// DerivedCategoriesEpoch is the migration-0029 optimistic-lock counter
	// paired with DerivedCategoriesJSON (REQ-FILT-217); restored alongside
	// it so a post-restore SetDerivedCategories call is not rejected by a
	// stale epoch mismatch.
	DerivedCategoriesEpoch int64 `json:"derived_categories_epoch"`
	// SenderRulesJSON is the migration-0119 JSON array of per-sender
	// category rules (issue #555); NULL means no rules.
	SenderRulesJSON *string `json:"sender_rules_json,omitempty"`
}

type MailboxRow struct {
	ID            int64  `json:"id"`
	PrincipalID   int64  `json:"principal_id"`
	ParentID      int64  `json:"parent_id"`
	Name          string `json:"name"`
	Attributes    int64  `json:"attributes"`
	UIDValidity   int64  `json:"uidvalidity"`
	UIDNext       int64  `json:"uidnext"`
	HighestModSeq int64  `json:"highest_modseq"`
	CreatedAtUs   int64  `json:"created_at_us"`
	UpdatedAtUs   int64  `json:"updated_at_us"`
	// Disposition is the category rendering hint (issue #333, migration
	// 0107): none/pinned/bundled/daily/weekly/filed.
	Disposition string `json:"disposition"`
	// Priority is the mailbox's rank in its principal's ranked-label
	// list; nil means unranked (migration 0107).
	Priority *int64 `json:"priority,omitempty"`
	// ColorHex is the migration-0008 JMAP Mailbox.color extension
	// (REQ-PROTO-56 / REQ-STORE-34); NULL when unset.
	ColorHex *string `json:"color_hex,omitempty"`
	// SortOrder is the migration-0023 RFC 8621 Section 2.1 Mailbox.sortOrder
	// property; 0 is a valid, meaningful value (default order), not "unset".
	SortOrder int64 `json:"sort_order"`
}

// MessageRow mirrors the messages table after migration 0024 removed the
// per-mailbox columns (mailbox_id, uid, modseq, flags, keywords_csv,
// snoozed_until_us) into the new message_mailboxes join table and added
// principal_id as a denorm column for query speed.
type MessageRow struct {
	ID             int64  `json:"id"`
	PrincipalID    int64  `json:"principal_id"`
	InternalDateUs int64  `json:"internal_date_us"`
	ReceivedAtUs   int64  `json:"received_at_us"`
	Size           int64  `json:"size"`
	BlobHash       string `json:"blob_hash"`
	BlobSize       int64  `json:"blob_size"`
	ThreadID       int64  `json:"thread_id"`
	EnvSubject     string `json:"env_subject"`
	EnvFrom        string `json:"env_from"`
	EnvTo          string `json:"env_to"`
	EnvCc          string `json:"env_cc"`
	EnvBcc         string `json:"env_bcc"`
	EnvReplyTo     string `json:"env_reply_to"`
	EnvMessageID   string `json:"env_message_id"`
	EnvInReplyTo   string `json:"env_in_reply_to"`
	EnvReferences  string `json:"env_references"`
	EnvDateUs      int64  `json:"env_date_us"`
	// DeliveryDisposition is the SMTP ingest path's recorded-at-insert
	// disposition (migration 0090, issue #143): "delivered_inbox" /
	// "delivered_junk", or "" for rows that predate the migration or
	// were written by a non-SMTP-ingest path. Never recomputed from
	// current mailbox membership -- see store.MessageDeliveryDisposition.
	DeliveryDisposition string `json:"delivery_disposition"`
	// IngestSource is the ingest path that produced this row (migration
	// 0105, issue #143): "" (not recorded), "smtp", "imap-import",
	// "jmap-import", "imap-append", "imap-copy", "mailing-list-archive",
	// or "gmail-import" -- see store.MessageIngestSource. Written once
	// by the insert caller, never recomputed.
	IngestSource string `json:"ingest_source"`
	// IngestSourceRef is ingest-path-specific free text alongside
	// IngestSource: the import account name for "imap-import", the
	// mailing list address for "mailing-list-archive", empty otherwise.
	IngestSourceRef string `json:"ingest_source_ref"`
	// InternalizePending is the migration-0043 external-image rewrite
	// marker (REQ-EXTIMG-91/97): true means the first JMAP Email/get on
	// this message must trigger the internalize rewriter before the body
	// is served. Losing it on restore would leave a bulk-imported
	// message's external images un-rewritten forever, since nothing else
	// ever re-arms the flag.
	InternalizePending bool `json:"internalize_pending,omitempty"`
	// Preview, HasAttachment and BodyMetaComputed are the migration-0059
	// precomputed body metadata (RFC 8621 Email.preview / hasAttachment):
	// restoring the already-computed values keeps them immediately
	// authoritative instead of forcing every message back through the
	// background body-meta sweep after a restore.
	Preview          string `json:"preview,omitempty"`
	HasAttachment    bool   `json:"has_attachment,omitempty"`
	BodyMetaComputed bool   `json:"body_meta_computed,omitempty"`
	// FailedImageCount and FailedImageState are the migration-0077
	// server-only retained state for the failed-external-image retry
	// affordance (issue #162): the origin URLs of images that failed to
	// internalize are never written to the stored body, so this state is
	// the only place they survive. Losing it on restore would hide the
	// Email.failedImageCount badge and disable retry for mail that
	// already lost its images before the backup was taken -- the
	// original URLs cannot be recovered from anywhere else.
	FailedImageCount int64  `json:"failed_image_count,omitempty"`
	FailedImageState string `json:"failed_image_state,omitempty"`
	// RetryableFailedImageCount and FailedImageReason are the
	// migration-0100 refinement of FailedImageCount/FailedImageState
	// (issue #271): which failures a retry can resolve, and the dominant
	// permanent-failure category. Restored alongside their migration-0077
	// counterparts for the same reason.
	RetryableFailedImageCount int64  `json:"retryable_failed_image_count,omitempty"`
	FailedImageReason         string `json:"failed_image_reason,omitempty"`
	// SnoozeWokeAtUs and SnoozeWokeForUs are the migration-0116 JMAP
	// snooze wake marker (issue #469): the instant the wake-up worker
	// released a due reminder, and the deadline that fell due. Both
	// nil until a reminder has fired, or once the marker clears
	// (message gains $seen, or is snoozed again). Restoring them keeps
	// a just-woken message's "why is this back" indication intact
	// across a backup/restore instead of silently losing it.
	SnoozeWokeAtUs  *int64 `json:"snooze_woke_at_us,omitempty"`
	SnoozeWokeForUs *int64 `json:"snooze_woke_for_us,omitempty"`
}

// MessageMailboxRow mirrors one row of the message_mailboxes join table
// introduced in migration 0024 (Wave 3.11 M:N membership), extended by
// migration 0049 (REQ-FLOW-33 received_to) and migration 0101 (issue
// #274 snooze wake destination). Each row records the per-(message,
// mailbox) state: IMAP UID, CONDSTORE modseq, flags, keywords, the
// optional snooze deadline and wake destination, and the envelope
// RCPT TO that produced the fan-out row (empty for non-inbound
// origins).
type MessageMailboxRow struct {
	MessageID      int64  `json:"message_id"`
	MailboxID      int64  `json:"mailbox_id"`
	UID            int64  `json:"uid"`
	ModSeq         int64  `json:"modseq"`
	Flags          int64  `json:"flags"`
	KeywordsCSV    string `json:"keywords_csv"`
	SnoozedUntilUs *int64 `json:"snoozed_until_us,omitempty"`
	// WakeMailboxID is the mailbox the message is added to when the
	// snooze wakes (migration 0101, issue #274). Nil when no
	// destination was chosen; the wake worker then resolves the
	// principal's Inbox.
	WakeMailboxID *int64 `json:"wake_mailbox_id,omitempty"`
	// ReceivedTo is the envelope RCPT TO captured by the receiving
	// listener (REQ-FLOW-33, migration 0049). Empty on rows that pre-
	// date migration 0049 and on the synthesised default for backfilled
	// rows.
	ReceivedTo string `json:"received_to,omitempty"`
}

// EmailPretrashMailboxRow mirrors one row of the email_pretrash_mailboxes
// table introduced in migration 0040. Each row records one (email_id,
// mailbox_id) pair that the message belonged to before being trashed.
type EmailPretrashMailboxRow struct {
	EmailID   int64 `json:"email_id"`
	MailboxID int64 `json:"mailbox_id"`
}

// MailingListRow mirrors the mailing_list table introduced in migration
// 0085 (epic #183, REQ-MLIST-01..05, Stage 1 storage foundation) and
// extended by migration 0086 (epic #184, REQ-MLIST-56..59). FK to
// principals(id) twice (principal_id: the backing Group principal, ON
// DELETE CASCADE; owner_id: ON DELETE RESTRICT), so restored after
// principals. ArchiveMailboxID (Stage 4, unused in S1) FKs mailboxes(id)
// ON DELETE SET NULL and is nullable.
type MailingListRow struct {
	ID                  int64   `json:"id"`
	PrincipalID         int64   `json:"principal_id"`
	PostingAddress      string  `json:"posting_address"`
	Domain              string  `json:"domain"`
	DisplayName         string  `json:"display_name"`
	OwnerID             int64   `json:"owner_id"`
	SubjectTag          *string `json:"subject_tag,omitempty"`
	ARCSeal             bool    `json:"arc_seal"`
	PostingPolicy       string  `json:"posting_policy"`
	SubscribePolicy     string  `json:"subscribe_policy"`
	BouncePolicyJSON    string  `json:"bounce_policy_json"`
	ArchiveMailboxID    *int64  `json:"archive_mailbox_id,omitempty"`
	MaxMessageSizeBytes int64   `json:"max_message_size_bytes"`
	UnsubscribeEnabled  bool    `json:"unsubscribe_enabled"`
	// ArchiveRetentionDays / ArchiveRetentionMaxMessages are the S4
	// archive age/count retention bounds (migration 0089,
	// REQ-MLIST-74). 0 means unbounded, mirroring MaxMessageSizeBytes.
	ArchiveRetentionDays        int64 `json:"archive_retention_days"`
	ArchiveRetentionMaxMessages int64 `json:"archive_retention_max_messages"`
	CreatedAtUs                 int64 `json:"created_at_us"`
	UpdatedAtUs                 int64 `json:"updated_at_us"`
}

// MailingListMemberRow mirrors the mailing_list_member table introduced
// in migration 0085 (epic #183, REQ-MLIST-02..04). FK to mailing_list(id)
// ON DELETE CASCADE, so restored after mailing_list. PrincipalID FKs
// principals(id) ON DELETE CASCADE and AddedBy FKs principals(id) ON
// DELETE SET NULL; exactly one of PrincipalID / ExternalAddress is set.
type MailingListMemberRow struct {
	ID              int64   `json:"id"`
	ListID          int64   `json:"list_id"`
	PrincipalID     *int64  `json:"principal_id,omitempty"`
	ExternalAddress *string `json:"external_address,omitempty"`
	State           string  `json:"state"`
	DeliveryMode    string  `json:"delivery_mode"`
	BounceScore     float64 `json:"bounce_score"`
	LastBounceAtUs  *int64  `json:"last_bounce_at_us,omitempty"`
	AddedAtUs       int64   `json:"added_at_us"`
	AddedBy         *int64  `json:"added_by,omitempty"`
}

// MailingListHeldPostRow mirrors the mailing_list_held_post table
// introduced in migration 0094 (issue #189, REQ-MLIST-80, moderation v2
// milestone). FK to mailing_list(id) ON DELETE CASCADE, so restored
// after mailing_list; DecidedBy FKs principals(id) ON DELETE SET NULL.
// BlobHash/BlobSize name a blob backed up generically via blob_refs (see
// manifest.go's TableNames comment); this row does not itself carry the
// blob bytes.
type MailingListHeldPostRow struct {
	ID              int64  `json:"id"`
	ListID          int64  `json:"list_id"`
	BlobHash        string `json:"blob_hash"`
	BlobSize        int64  `json:"blob_size"`
	FromAddress     string `json:"from_address"`
	Subject         string `json:"subject"`
	MessageID       string `json:"message_id"`
	AuthResultsJSON string `json:"auth_results_json"`
	Reason          string `json:"reason"`
	Status          string `json:"status"`
	HeldAtUs        int64  `json:"held_at_us"`
	DecidedAtUs     *int64 `json:"decided_at_us,omitempty"`
	DecidedBy       *int64 `json:"decided_by,omitempty"`
	DecisionNote    string `json:"decision_note"`
	// ArchivedAtUs is migration 0097's per-held-post exactly-once
	// archive-filing latch (issue #189 verification fix): nil until
	// fileArchive's ClaimMailingListHeldPostArchive call wins the CAS.
	ArchivedAtUs *int64 `json:"archived_at_us,omitempty"`
}

type StateChangeRow struct {
	ID             int64  `json:"id"`
	PrincipalID    int64  `json:"principal_id"`
	Seq            int64  `json:"seq"`
	EntityKind     string `json:"entity_kind"`
	EntityID       int64  `json:"entity_id"`
	ParentEntityID int64  `json:"parent_entity_id"`
	Op             int64  `json:"op"`
	// Cause classifies the mutation (REQ-EXTIMG-BG-INTERNAL-01).
	// 'user' or 'background'; defaults to 'user' on legacy bundles
	// (the omitempty tag preserves backwards compatibility for
	// pre-migration backups, and the storesqlite/storepg writer
	// substitutes 'user' on empty input).
	// default tag: pre-migration-0044 bundles omit this field; restore
	// substitutes 'user' so the NOT NULL constraint is satisfied.
	Cause        string `json:"cause,omitempty" default:"user"`
	ProducedAtUs int64  `json:"produced_at_us"`
}

type AuditLogRow struct {
	ID           int64  `json:"id"`
	AtUs         int64  `json:"at_us"`
	ActorKind    int64  `json:"actor_kind"`
	ActorID      string `json:"actor_id"`
	Action       string `json:"action"`
	Subject      string `json:"subject"`
	RemoteAddr   string `json:"remote_addr"`
	Outcome      int64  `json:"outcome"`
	Message      string `json:"message"`
	MetadataJSON string `json:"metadata_json"`
	PrincipalID  int64  `json:"principal_id"`
	// Domain is the migration-0075 REQ-ADM-307 operator-scope tag: the mail
	// domain an entry relates to, empty for domain-agnostic global actions.
	// Dropping it on restore would surface as domain-scoped operators
	// silently losing every pre-restore audit entry from their own filtered
	// view.
	Domain string `json:"domain"`
}

type CursorRow struct {
	Key string `json:"key"`
	Seq int64  `json:"seq"`
}

type QueueRow struct {
	ID              int64   `json:"id"`
	PrincipalID     *int64  `json:"principal_id,omitempty"`
	MailFrom        string  `json:"mail_from"`
	RcptTo          string  `json:"rcpt_to"`
	EnvelopeID      string  `json:"envelope_id"`
	BodyBlobHash    string  `json:"body_blob_hash"`
	HeadersBlobHash string  `json:"headers_blob_hash"`
	State           int64   `json:"state"`
	Attempts        int64   `json:"attempts"`
	LastAttemptAtUs int64   `json:"last_attempt_at_us"`
	NextAttemptAtUs int64   `json:"next_attempt_at_us"`
	LastError       string  `json:"last_error"`
	DSNNotifyFlags  int64   `json:"dsn_notify_flags"`
	DSNRet          int64   `json:"dsn_ret"`
	DSNEnvID        string  `json:"dsn_envid"`
	DSNOrcpt        string  `json:"dsn_orcpt"`
	IdempotencyKey  *string `json:"idempotency_key,omitempty"`
	CreatedAtUs     int64   `json:"created_at_us"`
	// HeaderOverlay is the REQ-MLIST-11 per-recipient header block
	// (migration 0087) Queue.deliver prepends to the shared body blob at
	// wire-delivery time. Empty for every row with no per-recipient
	// header variation.
	HeaderOverlay string `json:"header_overlay"`
	// MessageID is the RFC 5322 Message-ID header value captured from
	// the submitted body at enqueue time (migration 0096, issue #235).
	// Empty when the body had no parseable Message-ID header.
	MessageID string `json:"message_id"`
	// AuthenticatedLocal is the migration-0120 origin marker (issue
	// #559): true for a row an authenticated principal submitted or the
	// server generated, false for externally received bytes.
	AuthenticatedLocal bool `json:"authenticated_local"`
	// InteractiveSubmission is the migration-0122 marker (issue #565):
	// true for a message the user sent themselves (JMAP EmailSubmission,
	// SMTP submission), false for send-API and server-generated mail.
	InteractiveSubmission bool `json:"interactive_submission"`
}

type DKIMKeyRow struct {
	ID            int64  `json:"id"`
	Domain        string `json:"domain"`
	Selector      string `json:"selector"`
	Algorithm     int64  `json:"algorithm"`
	PrivateKeyPEM string `json:"private_key_pem"`
	PublicKeyB64  string `json:"public_key_b64"`
	Status        int64  `json:"status"`
	CreatedAtUs   int64  `json:"created_at_us"`
	RotatedAtUs   int64  `json:"rotated_at_us"`
}

// SRSSecretRow mirrors the srs_secrets table introduced in migration 0081
// (issue #204): keyed-MAC secrets internal/srs uses to sign and verify SRS
// return-path addresses on forwarded mail. No FK; rows are self-contained.
type SRSSecretRow struct {
	ID          int64  `json:"id"`
	Secret      []byte `json:"secret"`
	CreatedAtUs int64  `json:"created_at_us"`
}

type ACMEAccountRow struct {
	ID            int64  `json:"id"`
	DirectoryURL  string `json:"directory_url"`
	ContactEmail  string `json:"contact_email"`
	AccountKeyPEM string `json:"account_key_pem"`
	KID           string `json:"kid"`
	CreatedAtUs   int64  `json:"created_at_us"`
}

type ACMEOrderRow struct {
	ID             int64  `json:"id"`
	AccountID      int64  `json:"account_id"`
	HostnamesJSON  string `json:"hostnames_json"`
	Status         int64  `json:"status"`
	OrderURL       string `json:"order_url"`
	FinalizeURL    string `json:"finalize_url"`
	CertificateURL string `json:"certificate_url"`
	ChallengeType  int64  `json:"challenge_type"`
	UpdatedAtUs    int64  `json:"updated_at_us"`
	Error          string `json:"error"`
}

type ACMECertRow struct {
	Hostname      string `json:"hostname"`
	ChainPEM      string `json:"chain_pem"`
	PrivateKeyPEM string `json:"private_key_pem"`
	NotBeforeUs   int64  `json:"not_before_us"`
	NotAfterUs    int64  `json:"not_after_us"`
	Issuer        string `json:"issuer"`
	OrderID       *int64 `json:"order_id,omitempty"`
}

type WebhookRow struct {
	ID              int64  `json:"id"`
	OwnerKind       int64  `json:"owner_kind"`
	OwnerID         string `json:"owner_id"`
	TargetURL       string `json:"target_url"`
	HMACSecret      []byte `json:"hmac_secret,omitempty"`
	DeliveryMode    int64  `json:"delivery_mode"`
	RetryPolicyJSON string `json:"retry_policy_json"`
	Active          bool   `json:"active"`
	CreatedAtUs     int64  `json:"created_at_us"`
	UpdatedAtUs     int64  `json:"updated_at_us"`
	// Phase 3 Wave 3.5c Track C (REQ-HOOK-02 + REQ-HOOK-EXTRACTED-*).
	// All four fields default to zero / false for legacy rows so a
	// pre-Wave-3.5c bundle restores cleanly.
	TargetKind            int64 `json:"target_kind,omitempty"`
	BodyMode              int64 `json:"body_mode,omitempty"`
	ExtractedTextMaxBytes int64 `json:"extracted_text_max_bytes,omitempty"`
	TextRequired          bool  `json:"text_required,omitempty"`
	CreatedBy             int64 `json:"created_by,omitempty"`
}

type DMARCReportRow struct {
	ID            int64  `json:"id"`
	ReceivedAtUs  int64  `json:"received_at_us"`
	ReporterEmail string `json:"reporter_email"`
	ReporterOrg   string `json:"reporter_org"`
	ReportID      string `json:"report_id"`
	Domain        string `json:"domain"`
	DateBeginUs   int64  `json:"date_begin_us"`
	DateEndUs     int64  `json:"date_end_us"`
	XMLBlobHash   string `json:"xml_blob_hash"`
	ParsedOK      bool   `json:"parsed_ok"`
	ParseError    string `json:"parse_error"`
}

type DMARCRowRow struct {
	ID           int64  `json:"id"`
	ReportID     int64  `json:"report_id"`
	SourceIP     string `json:"source_ip"`
	Count        int64  `json:"count"`
	Disposition  int64  `json:"disposition"`
	SPFAligned   bool   `json:"spf_aligned"`
	DKIMAligned  bool   `json:"dkim_aligned"`
	SPFResult    string `json:"spf_result"`
	DKIMResult   string `json:"dkim_result"`
	HeaderFrom   string `json:"header_from"`
	EnvelopeFrom string `json:"envelope_from"`
	EnvelopeTo   string `json:"envelope_to"`
}

type JMAPStateRow struct {
	PrincipalID           int64 `json:"principal_id"`
	MailboxState          int64 `json:"mailbox_state"`
	EmailState            int64 `json:"email_state"`
	ThreadState           int64 `json:"thread_state"`
	IdentityState         int64 `json:"identity_state"`
	EmailSubmissionState  int64 `json:"email_submission_state"`
	VacationResponseState int64 `json:"vacation_response_state"`
	UpdatedAtUs           int64 `json:"updated_at_us"`
	// ShortcutCoachState is the migration-0020 JMAP state counter for
	// the ShortcutCoachStat datatype (REQ-PROTO-110..112). Zero for
	// rows written before migration 0020.
	ShortcutCoachState int64 `json:"shortcut_coach_state,omitempty"`
	// CategorySettingsState is the migration-0025 JMAP state counter
	// for the CategorySettings datatype (REQ-CAT-50). Zero for rows
	// written before migration 0025.
	CategorySettingsState int64 `json:"category_settings_state,omitempty"`
	// ManagedRuleState is the migration-0026 JMAP state counter for
	// the ManagedRule datatype (Wave 3.15 REQ-FLT-01..31). Zero for
	// rows written before migration 0026.
	ManagedRuleState int64 `json:"managed_rule_state,omitempty"`
	// SeenAddressState is the migration-0030 JMAP state counter for
	// the SeenAddress datatype (REQ-MAIL-11e..m). Zero for rows
	// written before migration 0030.
	SeenAddressState int64 `json:"seen_address_state,omitempty"`
	// InternalizeStatusState is the migration-0045 JMAP state counter
	// for the extimg internalize-worker's per-batch processed counter
	// (REQ-EXTIMG-BG-INTERNAL-20). Zero for rows written before
	// migration 0045.
	InternalizeStatusState int64 `json:"internalize_status_state,omitempty"`
	// The following are further per-datatype JMAP state counters, same
	// shape as the ones above: each is bumped by IncrementJMAPState on
	// every mutation to its datatype and read back by JMAP */get and
	// */changes to detect staleness. Resetting any of them to zero on
	// restore does not lose user data, but it does force every client
	// with a cached state token higher than the restored value into a
	// full resync of that datatype (cannotCalculateChanges) the next time
	// it polls -- restoring the counters avoids that disruption.
	SieveState            int64 `json:"sieve_state,omitempty"`
	AddressBookState      int64 `json:"address_book_state,omitempty"`
	ContactState          int64 `json:"contact_state,omitempty"`
	CalendarState         int64 `json:"calendar_state,omitempty"`
	CalendarEventState    int64 `json:"calendar_event_state,omitempty"`
	ConversationState     int64 `json:"conversation_state,omitempty"`
	MessageChatState      int64 `json:"message_chat_state,omitempty"`
	MembershipState       int64 `json:"membership_state,omitempty"`
	PushSubscriptionState int64 `json:"push_subscription_state,omitempty"`
	FileShareState        int64 `json:"file_share_state,omitempty"`
	IMAPImportState       int64 `json:"imap_import_state,omitempty"`
	EmailBulkJobState     int64 `json:"email_bulk_job_state,omitempty"`
	// migration 0129 (re #607).
	ExternalAccountState int64 `json:"external_account_state,omitempty"`
}

type JMAPEmailSubmissionRow struct {
	ID          string `json:"id"`
	EnvelopeID  string `json:"envelope_id"`
	PrincipalID int64  `json:"principal_id"`
	IdentityID  string `json:"identity_id"`
	EmailID     int64  `json:"email_id"`
	ThreadID    string `json:"thread_id"`
	SendAtUs    int64  `json:"send_at_us"`
	CreatedAtUs int64  `json:"created_at_us"`
	UndoStatus  string `json:"undo_status"`
	Properties  []byte `json:"properties,omitempty"`
	// External is true when the row was routed through an external SMTP
	// endpoint rather than herold's outbound queue (REQ-AUTH-EXT-SUBMIT-05,
	// migration 0069).
	External bool `json:"external,omitempty"`
	// HeldForReauth is true while an External row is parked waiting for the
	// identity's auth to recover (re #70, migration 0069).
	HeldForReauth bool `json:"held_for_reauth,omitempty"`
	// HoldDeadlineUs is the unix-micros expiry of the HeldForReauth park
	// window; NULL when the row is not held (migration 0069).
	HoldDeadlineUs *int64 `json:"hold_deadline_us,omitempty"`
	// RelayHeld is true while an External row is scheduled for its
	// undo-send / sendAt window but has not yet been claimed for relay
	// dispatch (re #478, migration 0114). A backup/restore that drops this
	// flag would surface as a message that silently never sends: the row
	// would never be found by ListDueExternalRelays and destroy would
	// answer cannotUnsend for a submission that was never handed to the
	// relay.
	RelayHeld bool `json:"relay_held,omitempty"`
}

type JMAPIdentityRow struct {
	ID            string `json:"id"`
	PrincipalID   int64  `json:"principal_id"`
	Name          string `json:"name"`
	Email         string `json:"email"`
	ReplyToJSON   []byte `json:"reply_to_json,omitempty"`
	BccJSON       []byte `json:"bcc_json,omitempty"`
	TextSignature string `json:"text_signature"`
	HTMLSignature string `json:"html_signature"`
	MayDelete     bool   `json:"may_delete"`
	CreatedAtUs   int64  `json:"created_at_us"`
	UpdatedAtUs   int64  `json:"updated_at_us"`
	// nullable:"true" — the DB column is TEXT (NULLable); empty Go string = SQL NULL.
	AvatarBlobHash string `json:"avatar_blob_hash,omitempty" nullable:"true"`
	AvatarBlobSize int64  `json:"avatar_blob_size,omitempty"`
	XFaceEnabled   bool   `json:"xface_enabled,omitempty"`
	// Identity verification (REQ-IDENT-01, migration 0048). Backup
	// preserves verified_at_us because it is durable per-row state. The
	// token / code hashes are short-lived (24h TTL) and have no value
	// post-restore — they are intentionally NOT backed up so the suite
	// re-issues on first interaction with an in-flight unverified row.
	VerifiedAtUs *int64 `json:"verified_at_us,omitempty"`
	// IsDefault is the herold Identity.isDefault extension (REQ-IDENT-70,
	// migration 0053). Durable per-row state: backed up so the default
	// pointer survives a backup/restore round-trip.
	IsDefault bool `json:"is_default,omitempty"`
	// Signature is the migration-0008 plain-text Identity.signature
	// extension (REQ-PROTO-57), orthogonal to TextSignature/HTMLSignature.
	// NULL when unset.
	Signature *string `json:"signature,omitempty"`
	// VerifyLastIssuedAtUs and VerifyWindowStartedAtUs/VerifyWindowCount
	// are the migration-0052 per-identity verification-resend rate-limit
	// bookkeeping (REQ-IDENT-36). Unlike the verification token/code
	// hashes below, these survive a successful verify by design (so a
	// user cannot escape the daily resend cap by re-verifying) --
	// dropping them on restore would silently reset that cap.
	VerifyLastIssuedAtUs    *int64 `json:"verify_last_issued_at_us,omitempty"`
	VerifyWindowStartedAtUs *int64 `json:"verify_window_started_at_us,omitempty"`
	VerifyWindowCount       int64  `json:"verify_window_count,omitempty"`
}

type TLSRPTFailureRow struct {
	ID                   int64  `json:"id"`
	RecordedAtUs         int64  `json:"recorded_at_us"`
	PolicyDomain         string `json:"policy_domain"`
	ReceivingMTAHostname string `json:"receiving_mta_hostname"`
	FailureType          int64  `json:"failure_type"`
	FailureCode          string `json:"failure_code"`
	FailureDetailJSON    string `json:"failure_detail_json"`
}

type BlobRefRow struct {
	Hash         string `json:"hash"`
	Size         int64  `json:"size"`
	RefCount     int64  `json:"ref_count"`
	LastChangeUs int64  `json:"last_change_us"`
}

type AddressBookRow struct {
	ID           int64   `json:"id"`
	PrincipalID  int64   `json:"principal_id"`
	Name         string  `json:"name"`
	Description  string  `json:"description"`
	ColorHex     *string `json:"color_hex,omitempty"`
	SortOrder    int64   `json:"sort_order"`
	IsSubscribed bool    `json:"is_subscribed"`
	IsDefault    bool    `json:"is_default"`
	RightsMask   int64   `json:"rights_mask"`
	CreatedAtUs  int64   `json:"created_at_us"`
	UpdatedAtUs  int64   `json:"updated_at_us"`
	ModSeq       int64   `json:"modseq"`
}

type ContactRow struct {
	ID            int64  `json:"id"`
	AddressBookID int64  `json:"address_book_id"`
	PrincipalID   int64  `json:"principal_id"`
	UID           string `json:"uid"`
	JSContactJSON []byte `json:"jscontact_json,omitempty"`
	DisplayName   string `json:"display_name"`
	GivenName     string `json:"given_name"`
	Surname       string `json:"surname"`
	OrgName       string `json:"org_name"`
	PrimaryEmail  string `json:"primary_email"`
	SearchBlob    string `json:"search_blob"`
	CreatedAtUs   int64  `json:"created_at_us"`
	UpdatedAtUs   int64  `json:"updated_at_us"`
	ModSeq        int64  `json:"modseq"`
}

type CalendarRow struct {
	ID           int64   `json:"id"`
	PrincipalID  int64   `json:"principal_id"`
	Name         string  `json:"name"`
	Description  string  `json:"description"`
	ColorHex     *string `json:"color_hex,omitempty"`
	SortOrder    int64   `json:"sort_order"`
	IsSubscribed bool    `json:"is_subscribed"`
	IsDefault    bool    `json:"is_default"`
	IsVisible    bool    `json:"is_visible"`
	TimeZoneID   string  `json:"time_zone_id"`
	RightsMask   int64   `json:"rights_mask"`
	CreatedAtUs  int64   `json:"created_at_us"`
	UpdatedAtUs  int64   `json:"updated_at_us"`
	ModSeq       int64   `json:"modseq"`
	// Migration 0126 import source; ImportProvider is empty for a
	// calendar owned in Herold.
	ImportProvider     string `json:"import_provider,omitempty"`
	ImportRemoteID     string `json:"import_remote_id,omitempty"`
	ImportSyncToken    string `json:"import_sync_token,omitempty"`
	ImportLastSyncAtUs int64  `json:"import_last_sync_at_us,omitempty"`
	ImportLastError    string `json:"import_last_error,omitempty"`
	ImportEnabled      bool   `json:"import_enabled,omitempty"`
}

type CalendarEventRow struct {
	ID             int64   `json:"id"`
	CalendarID     int64   `json:"calendar_id"`
	PrincipalID    int64   `json:"principal_id"`
	UID            string  `json:"uid"`
	JSCalendarJSON []byte  `json:"jscalendar_json,omitempty"`
	StartUs        int64   `json:"start_us"`
	EndUs          int64   `json:"end_us"`
	IsRecurring    bool    `json:"is_recurring"`
	RRuleJSON      []byte  `json:"rrule_json,omitempty"`
	Summary        string  `json:"summary"`
	OrganizerEmail *string `json:"organizer_email,omitempty"`
	Status         string  `json:"status"`
	CreatedAtUs    int64   `json:"created_at_us"`
	UpdatedAtUs    int64   `json:"updated_at_us"`
	ModSeq         int64   `json:"modseq"`
	// RemoteEventID is the provider event id (migration 0126).
	RemoteEventID string `json:"remote_event_id,omitempty"`
}

type ChatConversationRow struct {
	ID                   int64   `json:"id"`
	Kind                 string  `json:"kind"`
	Name                 *string `json:"name,omitempty"`
	Topic                *string `json:"topic,omitempty"`
	CreatedByPrincipalID int64   `json:"created_by_principal_id"`
	CreatedAtUs          int64   `json:"created_at_us"`
	UpdatedAtUs          int64   `json:"updated_at_us"`
	LastMessageAtUs      *int64  `json:"last_message_at_us,omitempty"`
	MessageCount         int64   `json:"message_count"`
	IsArchived           bool    `json:"is_archived"`
	ModSeq               int64   `json:"modseq"`
	// Wave 2.9.6 additive columns (migration 0013).
	ReadReceiptsEnabled bool   `json:"read_receipts_enabled"`
	RetentionSeconds    *int64 `json:"retention_seconds,omitempty"`
	EditWindowSeconds   *int64 `json:"edit_window_seconds,omitempty"`
}

// ChatAccountSettingsRow mirrors the chat_account_settings table
// (Phase 2 Wave 2.9.6, migration 0013). Per-principal defaults for
// chat retention (REQ-CHAT-92) and edit window (REQ-CHAT-20).
type ChatAccountSettingsRow struct {
	PrincipalID              int64 `json:"principal_id"`
	DefaultRetentionSeconds  int64 `json:"default_retention_seconds"`
	DefaultEditWindowSeconds int64 `json:"default_edit_window_seconds"`
	CreatedAtUs              int64 `json:"created_at_us"`
	UpdatedAtUs              int64 `json:"updated_at_us"`
}

type ChatMembershipRow struct {
	ID                   int64  `json:"id"`
	ConversationID       int64  `json:"conversation_id"`
	PrincipalID          int64  `json:"principal_id"`
	Role                 string `json:"role"`
	JoinedAtUs           int64  `json:"joined_at_us"`
	LastReadMessageID    *int64 `json:"last_read_message_id,omitempty"`
	IsMuted              bool   `json:"is_muted"`
	MuteUntilUs          *int64 `json:"mute_until_us,omitempty"`
	NotificationsSetting string `json:"notifications_setting"`
	ModSeq               int64  `json:"modseq"`
}

type ChatMessageRow struct {
	ID                int64   `json:"id"`
	ConversationID    int64   `json:"conversation_id"`
	SenderPrincipalID *int64  `json:"sender_principal_id,omitempty"`
	IsSystem          bool    `json:"is_system"`
	BodyText          *string `json:"body_text,omitempty"`
	BodyHTML          *string `json:"body_html,omitempty"`
	BodyFormat        string  `json:"body_format"`
	ReplyToMessageID  *int64  `json:"reply_to_message_id,omitempty"`
	ReactionsJSON     []byte  `json:"reactions_json,omitempty" nullable:"true"`
	AttachmentsJSON   []byte  `json:"attachments_json,omitempty" nullable:"true"`
	MetadataJSON      []byte  `json:"metadata_json,omitempty" nullable:"true"`
	EditedAtUs        *int64  `json:"edited_at_us,omitempty"`
	DeletedAtUs       *int64  `json:"deleted_at_us,omitempty"`
	CreatedAtUs       int64   `json:"created_at_us"`
	ModSeq            int64   `json:"modseq"`
}

type ChatBlockRow struct {
	BlockerPrincipalID int64   `json:"blocker_principal_id"`
	BlockedPrincipalID int64   `json:"blocked_principal_id"`
	CreatedAtUs        int64   `json:"created_at_us"`
	Reason             *string `json:"reason,omitempty"`
}

// ChatDMPairRow mirrors the chat_dm_pairs table introduced in
// migration 0034 (re #47). Each row maps the canonical unordered
// (pid_lo, pid_hi) pair to the DM conversation it backs; the unique
// primary key prevents duplicate DM conversations for the same pair.
type ChatDMPairRow struct {
	PidLo          int64 `json:"pid_lo"`
	PidHi          int64 `json:"pid_hi"`
	ConversationID int64 `json:"conversation_id"`
}

// SESSeenMessageRow mirrors the ses_seen_messages table introduced in
// migration 0018 (Phase 3 Wave 3.2, REQ-HOOK-SES-01..07). Used for
// SNS MessageId replay deduplication.
type SESSeenMessageRow struct {
	MessageID string `json:"message_id"`
	SeenAtUs  int64  `json:"seen_at_us"`
}

// EmailReactionRow mirrors the email_reactions table introduced in
// migration 0019 (Phase 3 Wave 3.9, REQ-PROTO-100..103,
// REQ-FLOW-100..108). One row per (email, emoji, principal); presence
// means the reaction exists.
type EmailReactionRow struct {
	EmailID     int64  `json:"email_id"`
	Emoji       string `json:"emoji"`
	PrincipalID int64  `json:"principal_id"`
	CreatedAtUs int64  `json:"created_at_us"`
}

// MessageReferenceRow mirrors the message_references table introduced in
// migration 0115 (issue #485, REQ-STORE-40): one row per Message-ID a
// message names in its own In-Reply-To or References header, keyed so
// the late-ancestor thread-merge lookup can find every already-stored
// message that names a given (not-yet-inserted) ancestor without
// scanning the principal's whole message set.
type MessageReferenceRow struct {
	PrincipalID         int64  `json:"principal_id"`
	MessageID           int64  `json:"message_id"`
	ReferencedMessageID string `json:"referenced_message_id"`
}

// CoachEventRow mirrors the coach_events table introduced in migration
// 0020 (Phase 3 Wave 3.10, REQ-PROTO-110..112). One row per invocation
// batch flushed by the suite.
type CoachEventRow struct {
	ID          int64  `json:"id"`
	PrincipalID int64  `json:"principal_id"`
	Action      string `json:"action"`
	InputMethod string `json:"input_method"`
	EventCount  int64  `json:"event_count"`
	OccurredAt  int64  `json:"occurred_at"`
	RecordedAt  int64  `json:"recorded_at"`
}

// CoachDismissRow mirrors the coach_dismiss table introduced in
// migration 0020 (Phase 3 Wave 3.10, REQ-PROTO-110..112). Per-principal,
// per-action dismissal bookkeeping; DismissUntil is nullable.
type CoachDismissRow struct {
	PrincipalID  int64  `json:"principal_id"`
	Action       string `json:"action"`
	DismissCount int64  `json:"dismiss_count"`
	DismissUntil *int64 `json:"dismiss_until,omitempty"`
	UpdatedAt    int64  `json:"updated_at"`
}

// LLMClassificationRow mirrors the llm_classifications table introduced
// in migration 0027 (REQ-FILT-66 / REQ-FILT-216 / G14). One row per
// delivered message; written at delivery, overwritten on re-classification.
// All nullable sub-record columns use pointers so absent fields round-trip
// as JSON null.
type LLMClassificationRow struct {
	MessageID              int64    `json:"message_id"`
	PrincipalID            int64    `json:"principal_id"`
	SpamVerdict            *string  `json:"spam_verdict,omitempty"`
	SpamConfidence         *float64 `json:"spam_confidence,omitempty"`
	SpamReason             *string  `json:"spam_reason,omitempty"`
	SpamPromptApplied      *string  `json:"spam_prompt_applied,omitempty"`
	SpamModel              *string  `json:"spam_model,omitempty"`
	SpamClassifiedAtUs     *int64   `json:"spam_classified_at_us,omitempty"`
	CategoryAssigned       *string  `json:"category_assigned,omitempty"`
	CategoryPromptApplied  *string  `json:"category_prompt_applied,omitempty"`
	CategoryModel          *string  `json:"category_model,omitempty"`
	CategoryClassifiedAtUs *int64   `json:"category_classified_at_us,omitempty"`
	// DeliveryOverride is non-nil exactly when a never-spam managed rule
	// kept this message out of Junk (migration 0108, REQ-FILT-02a /
	// REQ-FLT-16, issue #382): "filter:<rule name or id>".
	DeliveryOverride *string `json:"delivery_override,omitempty"`
	// SpamSignalsJSON and SpamHamSignalsJSON (migration 0111, re #396)
	// hold the classifier's reported spam_signals/ham_signals lists as
	// JSON-array-of-string text, nil when the classifier's response
	// carried neither key.
	SpamSignalsJSON    *string `json:"spam_signals_json,omitempty"`
	SpamHamSignalsJSON *string `json:"spam_ham_signals_json,omitempty"`
	// SpamInconsistent (migration 0111, re #396) is non-nil exactly when
	// a spam sub-record was written; 1 means SpamVerdict was "ham" while
	// SpamSignalsJSON named at least one spam signal, 0 means it was not.
	// int64 (not bool) because this generic row-reflection layer only
	// supports *int64/*string/*float64 nullable pointer kinds
	// (classifyField, engine.go), matching the underlying nullable
	// INTEGER sqlite column.
	SpamInconsistent *int64 `json:"spam_inconsistent,omitempty"`
	// SpamModelVerdict (migration 0112, re #396 second round) is the
	// plugin's own original verdict, non-nil exactly when the server
	// resolved a Ham verdict to Spam/Suspect because SpamSignalsJSON
	// matched a decisive signal; nil otherwise, including every row
	// classified before this column existed.
	SpamModelVerdict *string `json:"spam_model_verdict,omitempty"`
	// SpamDecisiveSignalMatch (migration 0117, re #489) is the canonical
	// decisive-signal rule name matched after synonym normalization,
	// non-nil exactly when SpamModelVerdict is non-nil; nil otherwise,
	// including every row classified before this column existed.
	SpamDecisiveSignalMatch *string `json:"spam_decisive_signal_match,omitempty"`
}

// SeenAddressRow mirrors the seen_addresses table introduced in
// migration 0030 (REQ-MAIL-11e..m). One row per (principal, email)
// pair; tracks send/receive counts and first/last-used timestamps.
type SeenAddressRow struct {
	ID            int64  `json:"id"`
	PrincipalID   int64  `json:"principal_id"`
	Email         string `json:"email"`
	DisplayName   string `json:"display_name"`
	FirstSeenAtUs int64  `json:"first_seen_at_us"`
	LastUsedAtUs  int64  `json:"last_used_at_us"`
	SendCount     int64  `json:"send_count"`
	ReceivedCount int64  `json:"received_count"`
}

// SessionRow mirrors one row of the sessions table introduced in
// migration 0039 (REQ-OPS-208, REQ-CLOG-06). Excluded from backup by
// default because sessions expire naturally and restoring stale rows
// would confuse TelemetryGate. The row is included in TableNames so
// VerifyBundle has a typed receiver; the backup writes an empty JSONL.
type SessionRow struct {
	SessionID                 string `json:"session_id"`
	PrincipalID               int64  `json:"principal_id"`
	CreatedAtUs               int64  `json:"created_at_us"`
	ExpiresAtUs               int64  `json:"expires_at_us"`
	ClientlogTelemetryEnabled bool   `json:"clientlog_telemetry_enabled"`
	ClientlogLivetailUntilUs  *int64 `json:"clientlog_livetail_until_us,omitempty"`
	// LastSeenAtUs (migration 0054), UserAgent/LastSeenIP (migration
	// 0066) and RevokedAtUs (migration 0068) complete the live schema.
	// The table itself is excluded from backup content entirely (see the
	// doc comment above and backup.go's writeEmptyJSONL call for
	// "sessions"), so these fields are never populated by a real dump;
	// they are declared for column-completeness parity with the schema.
	LastSeenAtUs int64  `json:"last_seen_at_us,omitempty"`
	UserAgent    string `json:"user_agent,omitempty"`
	LastSeenIP   string `json:"last_seen_ip,omitempty"`
	RevokedAtUs  *int64 `json:"revoked_at_us,omitempty"`
}

// SessionElevationRow mirrors one row of the session_elevations table
// introduced in migration 0067 (REQ-AUTH-74, issue #79) and extended by
// migration 0091 (REQ-AUTH-ELEV-CONFIG, issue #225) with a separate
// absolute deadline. Excluded from backup by default: elevation records
// expire after the idle or absolute TTL (defaults 15 minutes / 8 hours)
// and restoring stale rows into a fresh system has no effect because the
// parent session_id would also be absent. The row is listed in TableNames
// so VerifyBundle has a typed receiver; the backup writes an empty JSONL.
type SessionElevationRow struct {
	SessionID        string `json:"session_id"`
	PrincipalID      int64  `json:"principal_id"`
	ElevatedAt       int64  `json:"elevated_at_us"`
	IdleDeadline     int64  `json:"idle_deadline_us"`
	AbsoluteDeadline int64  `json:"absolute_deadline_us"`
	// Provider was added by migration 0133.
	Provider string `json:"provider"`
}

// APIKeyElevationRow mirrors one row of the api_key_elevations table
// introduced in migration 0110 (REQ-AUTH-74, REQ-AUTH-78, issue #357).
// Excluded from backup by default for the same reason as
// SessionElevationRow: elevation records expire after the idle or
// absolute TTL and restoring stale rows into a fresh system has no
// effect. The row is listed in TableNames so VerifyBundle has a typed
// receiver; the backup writes an empty JSONL.
type APIKeyElevationRow struct {
	APIKeyID         int64 `json:"api_key_id"`
	PrincipalID      int64 `json:"principal_id"`
	ElevatedAt       int64 `json:"elevated_at_us"`
	IdleDeadline     int64 `json:"idle_deadline_us"`
	AbsoluteDeadline int64 `json:"absolute_deadline_us"`
}

// OAuthAuthCodeRow mirrors one row of the oauth_auth_codes table
// introduced in migration 0082 (issue #199, REQ-AND-AUTH-01/02).
// Excluded from backup by default: authorization codes have a 60-second
// TTL and are single-use, so a restored row is always already expired
// or already consumed by the time any restore could complete. The row
// is listed in TableNames so VerifyBundle has a typed receiver; the
// backup writes an empty JSONL.
type OAuthAuthCodeRow struct {
	ID                  int64  `json:"id"`
	Hash                string `json:"hash"`
	ClientID            string `json:"client_id"`
	PrincipalID         int64  `json:"principal_id"`
	RedirectURI         string `json:"redirect_uri"`
	CodeChallenge       string `json:"code_challenge"`
	CodeChallengeMethod string `json:"code_challenge_method"`
	ScopeJSON           string `json:"scope_json"`
	FamilyID            string `json:"family_id"`
	CreatedAtUs         int64  `json:"created_at_us"`
	ExpiresAtUs         int64  `json:"expires_at_us"`
	UsedAtUs            *int64 `json:"used_at_us,omitempty"`
}

// OAuthRefreshTokenRow mirrors one row of the oauth_refresh_tokens table
// introduced in migration 0082 (issue #199, REQ-AND-AUTH-01/02).
// Excluded from backup by default: like sessions/session_elevations, a
// restored refresh token would resume a device's rotation chain into a
// system where its paired access token (an api_keys row, also excluded
// from restore expectations for ephemeral credentials) may no longer be
// live, and rotation-with-reuse-detection depends on the chain state
// being contemporaneous, not replayed from a snapshot. The row is
// listed in TableNames so VerifyBundle has a typed receiver; the backup
// writes an empty JSONL.
type OAuthRefreshTokenRow struct {
	ID          int64  `json:"id"`
	Hash        string `json:"hash"`
	FamilyID    string `json:"family_id"`
	PrincipalID int64  `json:"principal_id"`
	ClientID    string `json:"client_id"`
	ScopeJSON   string `json:"scope_json"`
	AccessKeyID *int64 `json:"access_key_id,omitempty"`
	CreatedAtUs int64  `json:"created_at_us"`
	ExpiresAtUs int64  `json:"expires_at_us"`
	RotatedAtUs *int64 `json:"rotated_at_us,omitempty"`
	RevokedAtUs *int64 `json:"revoked_at_us,omitempty"`
}

// ClientLogRow mirrors one row of the clientlog ring-buffer table
// introduced in migration 0037 (REQ-OPS-206, REQ-OPS-219).
// Nullable columns use pointers.  Excluded from backup by default;
// --include-clientlog opts in (REQ-OPS-206a).
type ClientLogRow struct {
	ID          int64   `json:"id"`
	Slice       string  `json:"slice"`
	ServerTS    int64   `json:"server_ts"`
	ClientTS    int64   `json:"client_ts"`
	ClockSkewMS int64   `json:"clock_skew_ms"`
	App         string  `json:"app"`
	Kind        string  `json:"kind"`
	Level       string  `json:"level"`
	UserID      *string `json:"user_id,omitempty"`
	SessionID   *string `json:"session_id,omitempty"`
	PageID      string  `json:"page_id"`
	RequestID   *string `json:"request_id,omitempty"`
	Route       *string `json:"route,omitempty"`
	BuildSHA    string  `json:"build_sha"`
	UA          string  `json:"ua"`
	Msg         string  `json:"msg"`
	Stack       *string `json:"stack,omitempty"`
	PayloadJSON string  `json:"payload_json"`
}

// TaggedAddressFilterRow mirrors the tagged_address_filters table
// introduced in migration 0050 (REQ-TAG-10..11, REQ-TAG-30..32). One
// row per (principal, base Identity, suffix) binding to a filing
// action and target label name.
type TaggedAddressFilterRow struct {
	ID             string `json:"id"`
	PrincipalID    int64  `json:"principal_id"`
	BaseIdentityID string `json:"base_identity_id"`
	Suffix         string `json:"suffix"`
	Action         string `json:"action"`
	LabelName      string `json:"label_name"`
	CreatedAtUs    int64  `json:"created_at_us"`
	UpdatedAtUs    int64  `json:"updated_at_us"`
}

// TaggedAddressDismissalRow mirrors the tagged_address_dismissals
// table introduced in migration 0051 (REQ-TAG-10, REQ-TAG-60..62).
// One row per (principal, base Identity, suffix) the user has
// explicitly dismissed; used only by the SPA banner gate.
type TaggedAddressDismissalRow struct {
	PrincipalID    int64  `json:"principal_id"`
	BaseIdentityID string `json:"base_identity_id"`
	Suffix         string `json:"suffix"`
	DismissedAtUs  int64  `json:"dismissed_at_us"`
}

// FileShareRow mirrors the file_shares table introduced in migration
// 0055 (REQ-SHARE-01..23, REQ-SHARE-10) and extended in migration 0057
// (REQ-SHARE-04). One row per owner-scoped, TTL-bounded share of a
// content-addressed blob.
type FileShareRow struct {
	ID                 string  `json:"id"`
	PrincipalID        int64   `json:"principal_id"`
	BlobHash           string  `json:"blob_hash"`
	BlobSize           int64   `json:"blob_size"`
	Filename           string  `json:"filename"`
	ContentType        string  `json:"content_type"`
	CreatedAtUs        int64   `json:"created_at_us"`
	ExpiresAtUs        int64   `json:"expires_at_us"`
	MaxDownloads       *int64  `json:"max_downloads,omitempty"`
	DownloadCount      int64   `json:"download_count"`
	PasswordHash       *string `json:"password_hash,omitempty"`
	State              string  `json:"state"`
	LastDownloadedAtUs *int64  `json:"last_downloaded_at_us,omitempty"`
	RevokedAtUs        *int64  `json:"revoked_at_us,omitempty"`
	// Message back-reference (REQ-SHARE-04, migration 0057). NULL while
	// pending; populated atomically on the pending -> active transition.
	// All three use omitempty so pre-0057 bundles restore without errors.
	SourceMessageID *string `json:"source_message_id,omitempty"`
	SourceSubject   *string `json:"source_subject,omitempty"`
	// SourceRecipients is a JSON array of recipient email addresses
	// (To + Cc + Bcc). Stored verbatim from the column; the backup
	// round-trip preserves the raw JSON text.
	SourceRecipients *string `json:"source_recipients,omitempty"`
	// RetentionUs is the per-share lifetime chosen at create time, in
	// microseconds, added by migration 0102 (issue #290). 0 means
	// unset (falls back to Config.DefaultTTL on confirm).
	RetentionUs int64 `json:"retention_us"`
}

// IMAPImportAccountRow mirrors one row of the imapimport_account table
// introduced in migration 0057 (issue #25, REQ-IMAP-IMP-02). The
// credential_ct column is a BLOB (AEAD-sealed ciphertext) serialised as
// base64 by encoding/json. BackfillFloorDate and LastSuccessAt are
// nullable unix-micros integers.
type IMAPImportAccountRow struct {
	ID          string `json:"id"`
	PrincipalID int64  `json:"principal_id"`
	// IdentityID is the migration-0062 owning JMAP Identity (issue #25,
	// decision 10); empty for legacy principal-scoped rows. Nullable TEXT
	// in the schema, matching PrincipalRow.AvatarBlobHash's
	// empty-string-is-NULL convention.
	IdentityID        string `json:"identity_id,omitempty" nullable:"true"`
	AccountName       string `json:"account_name"`
	Host              string `json:"host"`
	Port              int64  `json:"port"`
	TLSMode           string `json:"tls_mode"`
	Username          string `json:"username"`
	AuthMethod        string `json:"auth_method"`
	BackfillFloorDate *int64 `json:"backfill_floor_date,omitempty"` // unix-micros, NULL = no floor
	CredentialCT      []byte `json:"credential_ct" nullable:"true"` // base64, v1: prefix — NULLable BLOB in schema
	State             string `json:"state"`
	LastSuccessAt     *int64 `json:"last_success_at,omitempty"` // unix-micros, NULL = never
	LastError         string `json:"last_error"`
	DeletePropagates  bool   `json:"delete_propagates"` // SQLite 0/1, Postgres bool
	// ProvenanceMailboxID is the migration-0063 cached id of this
	// account's provenance label mailbox (issue #25, REQ-IMAP-IMP-100..
	// 101); NULL until the worker first enables the account and creates
	// the label.
	ProvenanceMailboxID *int64 `json:"provenance_mailbox_id,omitempty"`
	// DebugLog is the migration-0074 per-account verbosity toggle
	// (REQ-ADM-304, re #138), operator-set and persisted across restarts.
	DebugLog bool `json:"debug_log"`
	// ExcludedFoldersJSON is the JSON array of no-sync upstream folder
	// names, added by migration 0103 (issue #303/#305). "[]" means none.
	ExcludedFoldersJSON string `json:"excluded_folders_json"`
	// OwnAddressesJSON is the JSON array of operator-configured extra
	// own addresses, added by migration 0113 (re #396, third round).
	// "[]" means none.
	OwnAddressesJSON string `json:"own_addresses_json"`
	// LearnedAddressesJSON is the JSON array of addresses learned from
	// Delivered-To/X-Original-To headers, added by migration 0113 (re
	// #396, third round). NULL means the learning pass has never run
	// for this account; "[]" means it ran and found nothing more.
	LearnedAddressesJSON *string `json:"learned_addresses_json,omitempty" nullable:"true"`
	// AddressesLearnedAt is the unix-micros instant the learning pass
	// last wrote LearnedAddressesJSON, added by migration 0113. NULL
	// until it has run once.
	AddressesLearnedAt *int64 `json:"addresses_learned_at,omitempty"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
	// migration 0129 (re #607).
	RefusedSinceUs int64 `json:"refused_since_us"`
	// migration 0130 (re #602).
	OAuthProvider    string `json:"oauth_provider"`
	ErroredMigrating bool   `json:"errored_migrating"`
}

// IMAPImportFolderMapRow mirrors one row of the imapimport_folder_map
// table introduced in migration 0057 (issue #25, REQ-IMAP-IMP-10).
// PK is (account_id, upstream_folder).
type IMAPImportFolderMapRow struct {
	AccountID         string `json:"account_id"`
	UpstreamFolder    string `json:"upstream_folder"`
	HeroldMailboxName string `json:"herold_mailbox_name"`
}

// IMAPImportFolderCursorRow mirrors one row of the
// imapimport_folder_cursor table introduced in migration 0057
// (issue #25, REQ-IMAP-IMP-17, -24, -74). All cursor fields are
// non-null integers (default 0).
type IMAPImportFolderCursorRow struct {
	AccountID      string `json:"account_id"`
	UpstreamFolder string `json:"upstream_folder"`
	UIDValidity    int64  `json:"uidvalidity"`
	UIDNext        int64  `json:"uidnext"`
	LowWaterUID    int64  `json:"low_water_uid"`
	HighWaterUID   int64  `json:"high_water_uid"`
	HighestModSeq  int64  `json:"highest_modseq"`
}

// IMAPImportMessageStateRow mirrors one row of the
// imapimport_message_state table introduced in migration 0057
// (issue #25, REQ-IMAP-IMP-34 / REQ-IMAP-IMP-42). LastSyncedFlags is
// an INTEGER bitfield: bit0 = \Seen, bit1 = \Flagged.
type IMAPImportMessageStateRow struct {
	AccountID       string `json:"account_id"`
	UpstreamFolder  string `json:"upstream_folder"`
	UpstreamUID     int64  `json:"upstream_uid"`
	HeroldMessageID int64  `json:"herold_message_id"`
	HeroldMailboxID int64  `json:"herold_mailbox_id"`
	LastSyncedFlags int64  `json:"last_synced_flags"`
	// CopiedMessageID is the durable "already copied into a sub-account"
	// marker added by migration 0104 (issue #227, REQ-IMAP-IMP-106). 0
	// means not copied.
	CopiedMessageID int64 `json:"copied_message_id"`
	// MappedMailboxID is the folder-mapped mailbox added by migration
	// 0106 (issue #319). 0 means "equal to HeroldMailboxID" (the
	// pre-migration default; non-divergent).
	MappedMailboxID int64 `json:"mapped_mailbox_id"`
	// UpstreamMessageID and UpstreamSize are the upstream identity added
	// by migration 0121 (issue #561); "" / 0 mean not recorded.
	UpstreamMessageID string `json:"upstream_message_id"`
	UpstreamSize      int64  `json:"upstream_size"`
}

// SubAccountMigrationRow mirrors one row of the subaccount_migrations
// table introduced in migration 0104 (issue #227, REQ-SUBACCT-09,
// REQ-IMAP-IMP-106/107): the resumable-sweep bookkeeping for separating
// an Identity into its own sub-account.
type SubAccountMigrationRow struct {
	ID                string `json:"id"`
	ParentPrincipalID int64  `json:"parent_principal_id"`
	SubPrincipalID    int64  `json:"sub_principal_id"`
	IdentityID        string `json:"identity_id"`
	Status            string `json:"status"`
	MessagesTotal     int64  `json:"messages_total"`
	MessagesMoved     int64  `json:"messages_moved"`
	MessagesCopied    int64  `json:"messages_copied"`
	LastError         string `json:"last_error"`
	CreatedAtUs       int64  `json:"created_at_us"`
	UpdatedAtUs       int64  `json:"updated_at_us"`
}

// PushSubscriptionRow mirrors the push_subscription table introduced
// in migration 0017 (Phase 3 Wave 3.8a, REQ-PROTO-120..122), extended
// in migration 0078 (re #200) with transport + fcm_token for the FCM
// delivery path alongside Web Push. The JMAP keys.p256dh / keys.auth
// byte slices are persisted verbatim; JSON serialisation handles
// []byte as base64 automatically.
type PushSubscriptionRow struct {
	ID                     int64  `json:"id"`
	PrincipalID            int64  `json:"principal_id"`
	DeviceClientID         string `json:"device_client_id"`
	Transport              string `json:"transport"`
	FCMToken               string `json:"fcm_token"`
	URL                    string `json:"url"`
	P256DH                 []byte `json:"p256dh"`
	Auth                   []byte `json:"auth"`
	ExpiresAtUs            *int64 `json:"expires_at_us,omitempty"`
	TypesCSV               string `json:"types_csv"`
	VerificationCode       string `json:"verification_code"`
	Verified               bool   `json:"verified"`
	VAPIDKeyAtRegistration string `json:"vapid_key_at_registration"`
	NotificationRulesJSON  []byte `json:"notification_rules_json,omitempty" nullable:"true"`
	QuietHoursStartLocal   *int64 `json:"quiet_hours_start_local,omitempty"`
	QuietHoursEndLocal     *int64 `json:"quiet_hours_end_local,omitempty"`
	QuietHoursTZ           string `json:"quiet_hours_tz"`
	CreatedAtUs            int64  `json:"created_at_us"`
	UpdatedAtUs            int64  `json:"updated_at_us"`
}

// IdentitySubmissionRow mirrors the identity_submission table introduced
// in migration 0032 (REQ-AUTH-EXT-SUBMIT-01..10). Carries the external
// SMTP submission config for a JMAP Identity; FK to jmap_identities(id)
// ON DELETE CASCADE. Credential columns are AEAD-sealed BLOBs — treated
// as opaque []byte (base64 in JSONL). All BLOB columns are NULLable in the
// schema (absent credential type means unused auth method).
type IdentitySubmissionRow struct {
	IdentityID       string `json:"identity_id"`
	SubmitHost       string `json:"submit_host"`
	SubmitPort       int64  `json:"submit_port"`
	SubmitSecurity   string `json:"submit_security"`
	SubmitAuthMethod string `json:"submit_auth_method"`
	// SubmitUsername is the SMTP AUTH (SASL) username for password auth
	// (migration 0071, re #126). Empty string means "use the identity email".
	SubmitUsername      string  `json:"submit_username,omitempty" default:""`
	PasswordCT          []byte  `json:"password_ct,omitempty" nullable:"true"`
	OAuthAccessCT       []byte  `json:"oauth_access_ct,omitempty" nullable:"true"`
	OAuthRefreshCT      []byte  `json:"oauth_refresh_ct,omitempty" nullable:"true"`
	OAuthTokenEndpoint  *string `json:"oauth_token_endpoint,omitempty"`
	OAuthClientID       *string `json:"oauth_client_id,omitempty"`
	OAuthClientSecretCT []byte  `json:"oauth_client_secret_ct,omitempty" nullable:"true"`
	OAuthExpiresAtUs    *int64  `json:"oauth_expires_at_us,omitempty"`
	RefreshDueUs        *int64  `json:"refresh_due_us,omitempty"`
	State               string  `json:"state"`
	StateAtUs           int64   `json:"state_at_us"`
	CreatedAtUs         int64   `json:"created_at_us"`
	UpdatedAtUs         int64   `json:"updated_at_us"`
	// migration 0129 (re #607).
	RefusedSinceUs int64 `json:"refused_since_us"`
}

// JMAPIdentityAliasRow mirrors the jmap_identity_aliases table
// introduced in migration 0108 (issue #387, REQ-IDENT-01). PK is
// (identity_id, position); FK to jmap_identities(id) ON DELETE
// CASCADE. principal_id is a denormalized copy of the owning
// Identity's principal, kept in step by RebindJMAPIdentityPrincipal.
type JMAPIdentityAliasRow struct {
	IdentityID  string `json:"identity_id"`
	PrincipalID int64  `json:"principal_id"`
	Address     string `json:"address"`
	Position    int64  `json:"position"`
}

// SieveNamedScriptRow mirrors the sieve_named_scripts table introduced
// in migration 0042 (ManageSieve named-script storage, RFC 5804). PK is
// (principal_id, name); is_active flags the currently active script for
// a principal (at most one per principal, enforced by a partial unique index).
type SieveNamedScriptRow struct {
	PrincipalID int64  `json:"principal_id"`
	Name        string `json:"name"`
	Script      string `json:"script"`
	IsActive    bool   `json:"is_active"`
	UpdatedAtUs int64  `json:"updated_at_us"`
}

// InboundAttpolDomainRow mirrors the inbound_attpol_domain table
// introduced in migration 0014 (REQ-FLOW-ATTPOL-01). Per-domain inbound
// attachment policy; policy is "accept" or "reject_at_data".
type InboundAttpolDomainRow struct {
	Domain      string `json:"domain"`
	Policy      string `json:"policy"`
	RejectText  string `json:"reject_text"`
	UpdatedAtUs int64  `json:"updated_at_us"`
}

// InboundAttpolRecipientRow mirrors the inbound_attpol_recipient table
// introduced in migration 0014 (REQ-FLOW-ATTPOL-01). Per-recipient inbound
// attachment policy; policy is "accept" or "reject_at_data".
type InboundAttpolRecipientRow struct {
	Address     string `json:"address"`
	Policy      string `json:"policy"`
	RejectText  string `json:"reject_text"`
	UpdatedAtUs int64  `json:"updated_at_us"`
}

// SystemEventRow mirrors one row of the system_events ring-buffer table
// introduced in migration 0073 (REQ-ADM-304, re #142). Excluded from backup
// by default (--include-system-events opts in). No FK constraints.
type SystemEventRow struct {
	ID           int64  `json:"id"`
	Ts           int64  `json:"ts"`
	Action       string `json:"action"`
	ActorID      string `json:"actor_id"`
	Subject      string `json:"subject"`
	RemoteAddr   string `json:"remote_addr"`
	Outcome      int64  `json:"outcome"`
	Message      string `json:"message"`
	Domain       string `json:"domain"`
	MetadataJSON string `json:"metadata_json"`
}

// EmailBulkJobRow mirrors one row of the email_bulk_jobs table introduced
// in migration 0076 (issue #149/#161, REQ-PROTO-40..48 vendor extension
// https://netzhansa.com/jmap/email-bulk-mutation). Excluded from backup
// permanently: ephemeral operational state a restore cannot meaningfully
// resume mid-flight. FK to principals(id) ON DELETE CASCADE.
type EmailBulkJobRow struct {
	ID              int64  `json:"id"`
	PrincipalID     int64  `json:"principal_id"`
	FilterJSON      string `json:"filter_json"`
	PatchJSON       string `json:"patch_json"`
	Status          string `json:"status"`
	MatchedEstimate int64  `json:"matched_estimate"`
	Total           int64  `json:"total"`
	Processed       int64  `json:"processed"`
	TargetIDsJSON   string `json:"target_ids_json"`
	FailuresJSON    string `json:"failures_json"`
	ErrorMessage    string `json:"error_message"`
	CreatedAtUs     int64  `json:"created_at_us"`
	UpdatedAtUs     int64  `json:"updated_at_us"`
}

// OAuthClientRow mirrors one row of the oauth_clients table introduced in
// migration 0092 (issue #199, REQ-AND-AUTH-01/02): the DB-backed OAuth2
// client registry for the native-client authorization-code + PKCE grant.
// Unlike oauth_auth_codes / oauth_refresh_tokens (excluded from backup as
// ephemeral credentials), this table is durable configuration and is
// backed up like oidc_providers. ClientSecretHash is a hash, never
// plaintext, so backing it up carries the same exposure as any other
// secret-hash column already in the bundle (e.g. principals.password_hash).
type OAuthClientRow struct {
	ClientID         string  `json:"client_id"`
	Name             string  `json:"name"`
	RedirectURIsJSON string  `json:"redirect_uris_json"`
	ScopesJSON       string  `json:"scopes_json"`
	Public           bool    `json:"public"`
	ClientSecretHash *string `json:"client_secret_hash,omitempty"`
	CreatedAtUs      int64   `json:"created_at_us"`
}

// AppRow mirrors one row of the apps table introduced in migration 0118
// (issue #522, REQ-APP-01, REQ-APP-02). manifest_json and
// pending_manifest_json are nullable TEXT; secret_sealed is the
// secrets.Seal ciphertext, serialised as base64 by encoding/json.
type AppRow struct {
	ID                    int64   `json:"id"`
	AppKey                string  `json:"app_key"`
	Origin                string  `json:"origin"`
	ManifestJSON          *string `json:"manifest_json,omitempty" nullable:"true"`
	ManifestDigest        string  `json:"manifest_digest"`
	PendingManifestJSON   *string `json:"pending_manifest_json,omitempty" nullable:"true"`
	PendingManifestDigest string  `json:"pending_manifest_digest"`
	SecretSealed          []byte  `json:"secret_sealed"`
	State                 string  `json:"state"`
	AllPrincipals         bool    `json:"all_principals"` // SQLite 0/1, Postgres bool
	CreatedAtUs           int64   `json:"created_at_us"`
	UpdatedAtUs           int64   `json:"updated_at_us"`
	LastInvokedAtUs       int64   `json:"last_invoked_at_us"`
}

// AppPrincipalRow mirrors one row of the app_principals table
// introduced in migration 0118 (issue #522, REQ-APP-13). PK is
// (app_id, principal_id).
type AppPrincipalRow struct {
	AppID       int64 `json:"app_id"`
	PrincipalID int64 `json:"principal_id"`
}

// CalendarOAuthClientRow mirrors one row of calendar_oauth_clients
// (issue #574, migration 0123). client_secret_sealed is the
// secrets.Seal ciphertext, serialised as base64 by encoding/json.
type CalendarOAuthClientRow struct {
	Provider           string `json:"provider"`
	ClientID           string `json:"client_id"`
	ClientSecretSealed []byte `json:"client_secret_sealed"`
	AuthURL            string `json:"auth_url"`
	TokenURL           string `json:"token_url"`
	RevokeURL          string `json:"revoke_url"`
	Scope              string `json:"scope"`
	CreatedAtUs        int64  `json:"created_at_us"`
	UpdatedAtUs        int64  `json:"updated_at_us"`
}

// CalendarGrantRow mirrors one row of calendar_grants (issue #574,
// migration 0123). PK is (principal_id, provider).
type CalendarGrantRow struct {
	PrincipalID        int64  `json:"principal_id"`
	Provider           string `json:"provider"`
	RefreshTokenSealed []byte `json:"refresh_token_sealed"`
	Status             string `json:"status"`
	Scope              string `json:"scope"`
	AccountEmail       string `json:"account_email"`
	ConnectedAtUs      int64  `json:"connected_at_us"`
	UpdatedAtUs        int64  `json:"updated_at_us"`
	LastError          string `json:"last_error"`
	// migration 0129 (re #607).
	RefusedSinceUs int64 `json:"refused_since_us"`
}

// CalendarEventLinkRow mirrors one row of calendar_event_links (issue
// #574, migration 0123). PK is (principal_id, provider, ical_uid).
type CalendarEventLinkRow struct {
	PrincipalID    int64  `json:"principal_id"`
	Provider       string `json:"provider"`
	ICalUID        string `json:"ical_uid"`
	RemoteEventID  string `json:"remote_event_id"`
	Sequence       int64  `json:"sequence"`
	ResponseStatus string `json:"response_status"`
	UpdatedAtUs    int64  `json:"updated_at_us"`
}

// DataConversionRow mirrors one row of data_conversions (issue #596,
// migration 0128). PK is name.
type DataConversionRow struct {
	Name          string `json:"name"`
	CompletedAtUs int64  `json:"completed_at_us"`
}

// SpamLogRow mirrors one row of spam_log (issue #626, migrations 0132 and
// 0135).
type SpamLogRow struct {
	ID               int64    `json:"id"`
	AtUs             int64    `json:"at_us"`
	Source           string   `json:"source"`
	Verdict          string   `json:"verdict"`
	Score            *float64 `json:"score"`
	Outcome          string   `json:"outcome"`
	Reason           string   `json:"reason"`
	DeliveryOverride string   `json:"delivery_override"`
	DeliveryCause    string   `json:"delivery_cause"`
	Sender           string   `json:"sender"`
	SenderDomain     string   `json:"sender_domain"`
	Subject          string   `json:"subject"`
	MessageIDHeader  string   `json:"message_id_header"`
}

// SpamLogRecipientRow mirrors one row of spam_log_recipients (issue
// #626, migration 0132).
type SpamLogRecipientRow struct {
	LogID   int64  `json:"log_id"`
	Address string `json:"address"`
	Domain  string `json:"domain"`
	AtUs    int64  `json:"at_us"`
	IsSpam  bool   `json:"is_spam"`
}
