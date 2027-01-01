package store

import (
	"strconv"
	"strings"
	"time"
)

// RightsGain is an account receiving a right from somebody else. Applying
// it writes the account and ends every way of being signed in as it, in one
// transaction (re #634).
type RightsGain struct {
	// Principal is the account as it is after the gain.
	Principal Principal
	// Grant is a grant the gain consists of or includes; nil for a flag
	// change alone.
	Grant *Grant
	// ResetAccess also removes what a domain operator may have set up on
	// the account and its sub-accounts. The caller sets the password on
	// Principal.
	ResetAccess bool
	Now         time.Time
}

// SavedSieveScriptName is the named script that keeps a forwarding script
// an access reset took out of service.
const SavedSieveScriptName = "removed-on-rights-change"

// GainStatements returns the statements of a gain after the account and the
// grant are written, for the account pid and, with reset, its sub-accounts
// subs. The SQL is common to both backends; every value in it is a number
// or a constant.
func GainStatements(pid PrincipalID, subs []PrincipalID, reset bool, now time.Time) []string {
	ids := []string{strconv.FormatUint(uint64(pid), 10)}
	for _, sub := range subs {
		ids = append(ids, strconv.FormatUint(uint64(sub), 10))
	}
	fill := strings.NewReplacer(
		"{pid}", ids[0],
		"{mark}", strconv.FormatInt(int64(PrincipalFlagOperatorAccess), 10),
		"{ids}", "("+strings.Join(ids, ",")+")",
		"{now}", strconv.FormatInt(now.UnixMicro(), 10),
		"{forwards}", "(lower(script) LIKE '%redirect%' OR lower(script) LIKE '%notify%')",
		"{saved}", "'"+SavedSieveScriptName+"'",
		"{principalHook}", strconv.Itoa(int(WebhookOwnerPrincipal)),
	)
	stmts := []string{
		`DELETE FROM session_elevations WHERE principal_id = {pid}`,
		`DELETE FROM sessions WHERE principal_id = {pid}`,
		`UPDATE oauth_refresh_tokens SET revoked_at_us = {now} WHERE principal_id = {pid} AND revoked_at_us IS NULL`,
		`DELETE FROM oauth_auth_codes WHERE principal_id = {pid}`,
		`DELETE FROM api_keys WHERE principal_id = {pid}`,
	}
	if reset {
		stmts = append(stmts,
			// UpdatePrincipal keeps the mark; the reset is what ends it.
			`UPDATE principals SET flags = flags & ~{mark} WHERE id IN {ids}`,
			`DELETE FROM oidc_links WHERE principal_id IN {ids}`,
			`DELETE FROM grants WHERE resource_kind = 'mailbox'
			   AND resource_id IN (SELECT CAST(id AS TEXT) FROM mailboxes WHERE principal_id IN {ids})
			   AND NOT (subject_kind = 'principal' AND subject_id IN {ids})`,
			`DELETE FROM push_subscription WHERE principal_id IN {ids}`,
			// Copies and replies of sent mail, and what leaves for or
			// comes from a server or calendar somebody connected.
			`UPDATE jmap_identities SET bcc_json = CASE WHEN length(bcc_json) > 0 THEN substr(bcc_json, 1, 0) ELSE bcc_json END,
			   reply_to_json = CASE WHEN length(reply_to_json) > 0 THEN substr(reply_to_json, 1, 0) ELSE reply_to_json END
			 WHERE principal_id IN {ids}`,
			`UPDATE imapimport_account SET state = 'disabled'
			 WHERE principal_id IN {ids} AND state NOT IN ('disabled', 'migrated')`,
			`DELETE FROM calendar_grants WHERE principal_id IN {ids}`,
			`DELETE FROM identity_submission WHERE identity_id IN
			   (SELECT id FROM jmap_identities WHERE principal_id IN {ids})`,
			`UPDATE file_shares SET state = 'revoked', revoked_at_us = {now}
			 WHERE principal_id IN {ids} AND state <> 'revoked'`,
			`DELETE FROM webhooks WHERE owner_kind = {principalHook} AND owner_id IN
			   (SELECT CAST(id AS TEXT) FROM principals WHERE id IN {ids}
			    UNION SELECT canonical_email FROM principals WHERE id IN {ids})`,
			`UPDATE managed_rules SET enabled = FALSE
			 WHERE principal_id IN {ids} AND actions_json LIKE '%"forward"%'`,
			`INSERT INTO sieve_named_scripts (principal_id, name, script, is_active, updated_at_us)
			 SELECT principal_id, {saved}, script, FALSE, {now} FROM sieve_scripts
			  WHERE principal_id IN {ids} AND {forwards}
			 ON CONFLICT (principal_id, name) DO UPDATE SET script = excluded.script`,
			`UPDATE sieve_named_scripts SET is_active = FALSE WHERE principal_id IN {ids} AND {forwards}`,
			`DELETE FROM sieve_scripts WHERE principal_id IN {ids} AND {forwards}`,
		)
	}
	for i := range stmts {
		stmts[i] = fill.Replace(stmts[i])
	}
	return stmts
}
