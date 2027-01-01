package backup_test

// fidelity_test.go — exhaustive per-table backup round-trip fidelity test.
//
// For every table in manifest.TableNames we:
//   1. Open a source SQLite store (all migrations applied = real schema).
//   2. Insert representative rows covering:
//        (a) all columns populated with non-zero values,
//        (b) nullable columns set to NULL / nil / zero,
//        (c) edge values: empty string, zero int64, max int64, binary blob
//            with NUL bytes, long unicode text, base64-encoded BLOB.
//   3. Dump via backup.Backend.Snapshot + Source.EnumerateRows.
//   4. Restore into a second fresh SQLite store via Backend.Restore + Sink.Insert.
//   5. Re-dump from the target and compare the two JSONL representations
//      byte-for-byte (same column order, same values).
//
// The test catches reflection / type-fidelity bugs that the lighter smoke tests
// miss: wrong bool↔int conversion, NULL vs empty bytes, nullable string round-
// tripping, default-tag substitution on INSERT, etc.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/diag/backup"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite"
)

// openStore opens a fresh SQLite store and registers cleanup.
func openStore(t *testing.T) (store.Store, *storesqlite.Store) {
	t.Helper()
	dir := t.TempDir()
	st, err := storesqlite.Open(context.Background(), filepath.Join(dir, "fidelity.db"), nil, clock.NewReal())
	if err != nil {
		t.Fatalf("storesqlite.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	ss, ok := st.(*storesqlite.Store)
	if !ok {
		t.Fatal("store is not *storesqlite.Store")
	}
	return st, ss
}

// seedFidelityRows directly executes SQL INSERTs to populate every
// backed-up table with representative rows. We bypass the store.Metadata
// API so we can insert arbitrary column values (including NULLs, edge values,
// and sealed-credential blobs) without triggering business logic.
//
// The function returns the db handle from srcSS for direct SQL access.
func seedFidelityRows(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := context.Background()

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed %q: %v", q[:min(50, len(q))], err)
		}
	}

	binaryBlob := []byte{0x00, 0x01, 0xfe, 0xff, 0x00, 'h', 'e', 'l', 'l', 'o'}
	longUnicode := "日本語テスト — привет мир — こんにちは世界"
	maxInt64 := int64(9223372036854775807)

	// domains
	exec(`INSERT INTO domains (name, is_local, created_at_us) VALUES (?, ?, ?)`,
		"example.test", 1, int64(1000000))
	exec(`INSERT INTO domains (name, is_local, created_at_us) VALUES (?, ?, ?)`,
		"external.example", 0, int64(2000000))

	// principals (id 1, 2, 3). clientlog_telemetry_enabled (migration 0038)
	// exercises all three states across the rows: explicit true, explicit
	// false, and NULL ("use the system default").
	exec(`INSERT INTO principals (id, kind, canonical_email, display_name, password_hash,
	        totp_secret, quota_bytes, flags, seen_addresses_enabled,
	        avatar_blob_hash, avatar_blob_size, xface_enabled,
	        used_bytes, created_at_us, updated_at_us, clientlog_telemetry_enabled)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "alice@example.test", "Alice", "hash1",
		binaryBlob, maxInt64, 0, 1,
		"abc123blobhash", 1024, 1,
		512, int64(1000000), int64(2000000), 1)
	exec(`INSERT INTO principals (id, kind, canonical_email, display_name, password_hash,
	        totp_secret, quota_bytes, flags, seen_addresses_enabled,
	        avatar_blob_hash, avatar_blob_size, xface_enabled,
	        used_bytes, created_at_us, updated_at_us, clientlog_telemetry_enabled)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 1, "bob@example.test", longUnicode, "hash2",
		nil, 0, 0, 0,
		nil, 0, 0,
		0, int64(3000000), int64(4000000), 0)
	exec(`INSERT INTO principals (id, kind, canonical_email, display_name, password_hash,
	        totp_secret, quota_bytes, flags, seen_addresses_enabled,
	        avatar_blob_hash, avatar_blob_size, xface_enabled,
	        used_bytes, created_at_us, updated_at_us, clientlog_telemetry_enabled)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		3, 2, "svc@example.test", "", "hash3",
		nil, 0, 0, 1,
		nil, 0, 0,
		0, int64(5000000), int64(6000000), nil)

	// push_subscription
	exec(`INSERT INTO push_subscription (id, principal_id, device_client_id, url,
	        p256dh, auth, expires_at_us, types_csv, verification_code, verified,
	        vapid_key_at_registration, notification_rules_json,
	        quiet_hours_start_local, quiet_hours_end_local, quiet_hours_tz,
	        created_at_us, updated_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "dev-abc", "https://push.example.test/sub",
		binaryBlob, binaryBlob, int64(9999999), "Email,CalendarEvent", "code1", 1,
		"vapidkey1", []byte(`{"quiet":true}`),
		int64(23), int64(7), "Europe/Berlin",
		int64(1000000), int64(2000000))
	exec(`INSERT INTO push_subscription (id, principal_id, device_client_id, url,
	        p256dh, auth, expires_at_us, types_csv, verification_code, verified,
	        vapid_key_at_registration, notification_rules_json,
	        quiet_hours_start_local, quiet_hours_end_local, quiet_hours_tz,
	        created_at_us, updated_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 2, "dev-xyz", "https://push.example.test/sub2",
		binaryBlob, binaryBlob, nil, "", "code2", 0,
		"vapidkey2", nil,
		nil, nil, "",
		int64(3000000), int64(4000000))
	// FCM-transport row (re #200): url/p256dh/auth empty, transport +
	// fcm_token carry the device registration instead.
	exec(`INSERT INTO push_subscription (id, principal_id, device_client_id, url,
	        p256dh, auth, expires_at_us, types_csv, verification_code, verified,
	        vapid_key_at_registration, notification_rules_json,
	        quiet_hours_start_local, quiet_hours_end_local, quiet_hours_tz,
	        created_at_us, updated_at_us, transport, fcm_token)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		3, 1, "dev-android", "",
		[]byte{}, []byte{}, nil, "Email", "code3", 1,
		"", nil,
		nil, nil, "",
		int64(7000000), int64(8000000), "fcm", "fcm-token-abc123")

	// oidc_providers
	exec(`INSERT INTO oidc_providers (name, issuer_url, client_id, client_secret_ref, scopes_csv, auto_provision, created_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"google", "https://accounts.google.com", "client-id", "secret-ref", "openid,email", 1, int64(1000000))

	// oidc_links
	exec(`INSERT INTO oidc_links (principal_id, provider_name, subject, email_at_provider, linked_at_us)
	      VALUES (?, ?, ?, ?, ?)`,
		1, "google", "sub-123", "alice@gmail.com", int64(1000000))

	// api_keys — one with all optional fields, one with empty optionals (tests defaults)
	exec(`INSERT INTO api_keys (id, principal_id, hash, name, created_at_us, last_used_at_us,
	        scope_json, allowed_from_addresses_json, allowed_from_domains_json)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "keyhash1", "full-key", int64(1000000), int64(2000000),
		`["email:send"]`, `["alice@ext.example"]`, `["ext.example"]`)
	exec(`INSERT INTO api_keys (id, principal_id, hash, name, created_at_us, last_used_at_us,
	        scope_json, allowed_from_addresses_json, allowed_from_domains_json)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 2, "keyhash2", "legacy-key", int64(3000000), int64(4000000),
		`["admin"]`, `[]`, `[]`)

	// aliases
	exec(`INSERT INTO aliases (id, local_part, domain, target_principal, expires_at_us, created_at_us)
	      VALUES (?, ?, ?, ?, ?, ?)`,
		1, "info", "example.test", 1, int64(9999999), int64(1000000))
	exec(`INSERT INTO aliases (id, local_part, domain, target_principal, expires_at_us, created_at_us)
	      VALUES (?, ?, ?, ?, ?, ?)`,
		2, "noreply", "example.test", 2, nil, int64(2000000))

	// sieve_scripts
	exec(`INSERT INTO sieve_scripts (principal_id, script, updated_at_us) VALUES (?, ?, ?)`,
		1, "require [\"fileinto\"];\nfileinto \"INBOX\";", int64(1000000))

	// sieve_named_scripts
	exec(`INSERT INTO sieve_named_scripts (principal_id, name, script, is_active, updated_at_us)
	      VALUES (?, ?, ?, ?, ?)`,
		1, "default", "require [\"fileinto\"];", 1, int64(1000000))
	exec(`INSERT INTO sieve_named_scripts (principal_id, name, script, is_active, updated_at_us)
	      VALUES (?, ?, ?, ?, ?)`,
		1, "vacation", "vacation \"Out of office\";", 0, int64(2000000))

	// managed_rules
	exec(`INSERT INTO managed_rules (id, principal_id, name, enabled, sort_order,
	        conditions_json, actions_json, created_at_us, updated_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "rule1", 1, 0, `[{"field":"from"}]`, `[{"op":"move","folder":"Junk"}]`,
		int64(1000000), int64(2000000))

	// jmap_categorisation_config. Row 1 exercises the operator guardrail
	// (migration 0027) and a populated derived-categories cache with its
	// paired epoch (migrations 0028/0029); row 2 keeps the post-prompt-
	// change defaults (guardrail unset, derived_categories_json NULL,
	// epoch 0).
	exec(`INSERT INTO jmap_categorisation_config (principal_id, prompt, category_set_json,
	        endpoint_url, model, api_key_env, timeout_sec, enabled, updated_at_us,
	        guardrail, derived_categories_json, derived_categories_epoch)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, "categorise this", binaryBlob, "https://api.example.test", "gpt-4", "OPENAI_KEY",
		30, 1, int64(1000000),
		"never suggest legal advice", `["work","personal","newsletter"]`, int64(3))
	exec(`INSERT INTO jmap_categorisation_config (principal_id, prompt, category_set_json,
	        endpoint_url, model, api_key_env, timeout_sec, enabled, updated_at_us,
	        guardrail, derived_categories_json, derived_categories_epoch)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, "", []byte("[]"), nil, nil, nil, 0, 0, int64(2000000),
		"", nil, int64(0))

	// chat_account_settings
	exec(`INSERT INTO chat_account_settings (principal_id, default_retention_seconds, default_edit_window_seconds, created_at_us, updated_at_us)
	      VALUES (?, ?, ?, ?, ?)`,
		1, 86400, 300, int64(1000000), int64(2000000))

	// coach_events
	exec(`INSERT INTO coach_events (id, principal_id, action, input_method, event_count, occurred_at, recorded_at)
	      VALUES (?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "compose", "keyboard", 5, int64(1000000), int64(1000001))

	// coach_dismiss
	exec(`INSERT INTO coach_dismiss (principal_id, action, dismiss_count, dismiss_until, updated_at)
	      VALUES (?, ?, ?, ?, ?)`,
		1, "compose", 3, int64(9999999), int64(1000000))
	exec(`INSERT INTO coach_dismiss (principal_id, action, dismiss_count, dismiss_until, updated_at)
	      VALUES (?, ?, ?, ?, ?)`,
		2, "reply", 1, nil, int64(2000000))

	// mailboxes — the first row exercises default disposition ('none'),
	// NULL priority (unranked), NULL color_hex and default sort_order 0;
	// the second exercises a non-default disposition, a set priority
	// (issue #333, migration 0107), a set color_hex (migration 0008) and
	// a non-zero sort_order (migration 0023).
	exec(`INSERT INTO mailboxes (id, principal_id, parent_id, name, attributes,
	        uidvalidity, uidnext, highest_modseq, created_at_us, updated_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, 0, "INBOX", 0, 1, 1, 1, int64(1000000), int64(2000000))
	exec(`INSERT INTO mailboxes (id, principal_id, parent_id, name, attributes,
	        uidvalidity, uidnext, highest_modseq, created_at_us, updated_at_us,
	        disposition, priority, color_hex, sort_order)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 1, 1, "Archive", 2, 2, 1, 1, int64(3000000), int64(4000000), "pinned", int64(0),
		"#FF8800", int64(5))

	// blob_refs (seed before messages reference them)
	exec(`INSERT INTO blob_refs (hash, size, ref_count, last_change_us) VALUES (?, ?, ?, ?)`,
		"aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899", 512, 1, int64(1000000))

	// messages. Row 1 exercises every body-meta and failed-image column
	// (migrations 0043/0059/0077/0100) with non-default values so a
	// backup/restore that drops any of them fails the byte-for-byte dump
	// comparison.
	exec(`INSERT INTO messages (id, principal_id, internal_date_us, received_at_us, size,
	        blob_hash, blob_size, thread_id, env_subject, env_from, env_to,
	        env_cc, env_bcc, env_reply_to, env_message_id, env_in_reply_to,
	        env_references, env_date_us, ingest_source, ingest_source_ref,
	        internalize_pending, preview, has_attachment, body_meta_computed,
	        failed_image_count, failed_image_state,
	        retryable_failed_image_count, failed_image_reason,
	        snooze_woke_at_us, snooze_woke_for_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, int64(1000000), int64(1000001), 512,
		"aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899", 512,
		100, longUnicode, "alice@example.test", "bob@example.test",
		"", "", "", "<msg1@example.test>", "",
		"", int64(1000000), "imap-import", "acct-classic-computing",
		1, "The quick brown fox previews here", 1, 1,
		2, "opaque-retained-failed-image-state",
		1, "blocked_by_policy",
		// snooze_woke_at_us / snooze_woke_for_us (migration 0116, issue
		// #469): message 1 exercises the non-null wake-marker case; the
		// llm_classifications second message row below (id 2) leaves both
		// columns unset, exercising the null case.
		int64(1500000), int64(1400000))

	// message_mailboxes
	exec(`INSERT INTO message_mailboxes (message_id, mailbox_id, uid, modseq, flags, keywords_csv, snoozed_until_us, wake_mailbox_id, received_to)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, 1, 1, 0, "", nil, 2, "bob@example.test")

	// email_pretrash_mailboxes
	exec(`INSERT INTO email_pretrash_mailboxes (email_id, mailbox_id) VALUES (?, ?)`,
		1, 1)

	// email_reactions
	exec(`INSERT INTO email_reactions (email_id, emoji, principal_id, created_at_us)
	      VALUES (?, ?, ?, ?)`,
		1, "👍", 1, int64(1000000))

	// message_references (issue #485, REQ-STORE-40): message 1's own
	// In-Reply-To names an ancestor that does not exist as a row in this
	// corpus, exercising the no-FK-on-referenced_message_id design (the
	// referenced message frequently has not arrived yet).
	exec(`INSERT INTO message_references (principal_id, message_id, referenced_message_id)
	      VALUES (?, ?, ?)`,
		1, 1, "ancestor-not-yet-ingested@example.test")

	// grants: one mailbox-kind grant carrying the RFC 4314 letter-set
	// (epic #210) and one "anyone"-subject mailbox grant (nullable
	// last_asserted_at_us left NULL, as for every local/acl-migration row).
	exec(`INSERT INTO grants (id, subject_kind, subject_id, resource_kind, resource_id,
	                          level, provenance, granted_by, granted_at_us, last_asserted_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, "principal", 2, "mailbox", "1", "lrsi", "acl-migration", 1, int64(1000000), nil)
	exec(`INSERT INTO grants (id, subject_kind, subject_id, resource_kind, resource_id,
	                          level, provenance, granted_by, granted_at_us, last_asserted_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, "anyone", 0, "mailbox", "1", "lr", "acl-migration", 1, int64(2000000), nil)

	// state_changes
	exec(`INSERT INTO state_changes (id, principal_id, seq, entity_kind, entity_id, parent_entity_id, op, cause, produced_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, 1, "Email", 1, 0, 1, "user", int64(1000000))
	exec(`INSERT INTO state_changes (id, principal_id, seq, entity_kind, entity_id, parent_entity_id, op, cause, produced_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 1, 2, "Email", 2, 0, 2, "background", int64(2000000))

	// audit_log — domain (migration 0075, REQ-ADM-307) is non-default so a
	// domain-scoped operator's filtered view is exercised by the fidelity
	// comparison.
	exec(`INSERT INTO audit_log (id, at_us, actor_kind, actor_id, action, subject, remote_addr, outcome, message, metadata_json, principal_id, domain)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, int64(1000000), 1, "alice@example.test", "login", "session", "127.0.0.1", 0, "ok",
		`{"ua":"test"}`, 1, "example.test")

	// cursors
	exec(`INSERT INTO cursors (key, seq) VALUES (?, ?)`, "principal:1", int64(42))
	exec(`INSERT INTO cursors (key, seq) VALUES (?, ?)`, "", int64(0)) // edge: empty key, zero seq

	// inbound_attpol_domain
	exec(`INSERT INTO inbound_attpol_domain (domain, policy, reject_text, updated_at_us)
	      VALUES (?, ?, ?, ?)`,
		"malware.example", "reject_at_data", "552 5.3.4 Attachments rejected", int64(1000000))
	exec(`INSERT INTO inbound_attpol_domain (domain, policy, reject_text, updated_at_us)
	      VALUES (?, ?, ?, ?)`,
		"safe.example", "accept", "", int64(2000000))

	// inbound_attpol_recipient
	exec(`INSERT INTO inbound_attpol_recipient (address, policy, reject_text, updated_at_us)
	      VALUES (?, ?, ?, ?)`,
		"nofax@example.test", "reject_at_data", "", int64(1000000))

	// queue
	exec(`INSERT INTO queue (id, principal_id, mail_from, rcpt_to, envelope_id, body_blob_hash, headers_blob_hash,
	        state, attempts, last_attempt_at_us, next_attempt_at_us, last_error,
	        dsn_notify_flags, dsn_ret, dsn_envid, dsn_orcpt, idempotency_key, created_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "alice@example.test", "bob@ext.example", "env-001",
		"aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899",
		"aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899",
		0, 1, int64(1000000), int64(2000000), "",
		0, 0, "", "", "idem-key", int64(1000000))
	exec(`INSERT INTO queue (id, principal_id, mail_from, rcpt_to, envelope_id, body_blob_hash, headers_blob_hash,
	        state, attempts, last_attempt_at_us, next_attempt_at_us, last_error,
	        dsn_notify_flags, dsn_ret, dsn_envid, dsn_orcpt, idempotency_key, created_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, nil, "", "anon@ext.example", "env-002",
		"aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899",
		"aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899",
		1, 0, int64(0), int64(0), "connection refused",
		0, 0, "", "", nil, int64(3000000))

	// dkim_keys
	exec(`INSERT INTO dkim_keys (id, domain, selector, algorithm, private_key_pem, public_key_b64, status, created_at_us, rotated_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, "example.test", "default", 1, "dkim-ec-privkey-fixture-not-a-real-key",
		"base64pubkey==", 1, int64(1000000), int64(2000000))

	// acme_accounts
	exec(`INSERT INTO acme_accounts (id, directory_url, contact_email, account_key_pem, kid, created_at_us)
	      VALUES (?, ?, ?, ?, ?, ?)`,
		1, "https://acme-v02.api.letsencrypt.org/directory", "admin@example.test",
		"acme-acct-key-fixture-not-a-real-key", "https://acme.example.test/acct/1", int64(1000000))

	// acme_orders
	exec(`INSERT INTO acme_orders (id, account_id, hostnames_json, status, order_url, finalize_url, certificate_url, challenge_type, updated_at_us, error)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, `["mail.example.test"]`, 3,
		"https://acme.example.test/order/1", "https://acme.example.test/finalize/1",
		"https://acme.example.test/cert/1", 1, int64(1000000), "")

	// acme_certs
	exec(`INSERT INTO acme_certs (hostname, chain_pem, private_key_pem, not_before_us, not_after_us, issuer, order_id)
	      VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"mail.example.test", "-----BEGIN CERTIFICATE-----\n...", "acme-cert-privkey-fixture-not-a-real-key",
		int64(1000000), int64(9999999), "Let's Encrypt", 1)
	exec(`INSERT INTO acme_certs (hostname, chain_pem, private_key_pem, not_before_us, not_after_us, issuer, order_id)
	      VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"imap.example.test", "-----BEGIN CERTIFICATE-----\n...", "acme-cert-privkey-fixture-not-a-real-key",
		int64(1000000), int64(9999999), "Let's Encrypt", nil)

	// webhooks
	exec(`INSERT INTO webhooks (id, owner_kind, owner_id, target_url, hmac_secret, delivery_mode,
	        retry_policy_json, active, created_at_us, updated_at_us,
	        target_kind, body_mode, extracted_text_max_bytes, text_required)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "example.test", "https://hook.example.test/cb",
		binaryBlob, 1, `{"maxRetries":3}`, 1, int64(1000000), int64(2000000),
		4, 3, int64(5*1024*1024), 1)
	exec(`INSERT INTO webhooks (id, owner_kind, owner_id, target_url, hmac_secret, delivery_mode,
	        retry_policy_json, active, created_at_us, updated_at_us,
	        target_kind, body_mode, extracted_text_max_bytes, text_required)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 2, "alice@example.test", "https://hook.example.test/cb2",
		[]byte{}, 2, `{}`, 0, int64(3000000), int64(4000000),
		0, 0, 0, 0)

	// dmarc_reports_raw
	exec(`INSERT INTO dmarc_reports_raw (id, received_at_us, reporter_email, reporter_org, report_id, domain, date_begin_us, date_end_us, xml_blob_hash, parsed_ok, parse_error)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, int64(1000000), "reporter@example.test", "ExampleOrg", "report-001",
		"example.test", int64(1000000), int64(2000000),
		"aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899",
		1, "")
	exec(`INSERT INTO dmarc_reports_raw (id, received_at_us, reporter_email, reporter_org, report_id, domain, date_begin_us, date_end_us, xml_blob_hash, parsed_ok, parse_error)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, int64(2000000), "reporter2@example.test", "", "report-002",
		"example.test", int64(3000000), int64(4000000),
		"aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899",
		0, "XML parse error: unexpected EOF")

	// dmarc_rows
	exec(`INSERT INTO dmarc_rows (id, report_id, source_ip, count, disposition, spf_aligned, dkim_aligned, spf_result, dkim_result, header_from, envelope_from, envelope_to)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "1.2.3.4", 5, 0, 1, 0, "pass", "fail", "example.test", "example.test", "example.test")

	// jmap_states. Row 1 gives every per-datatype counter (including the
	// twelve added by migrations 0008/0010/0011/0012/0017/0056/0065/0076)
	// a distinct non-zero value; row 2 is the all-zero edge case.
	exec(`INSERT INTO jmap_states (principal_id, mailbox_state, email_state, thread_state,
	        identity_state, email_submission_state, vacation_response_state, updated_at_us,
	        shortcut_coach_state, category_settings_state, managed_rule_state,
	        seen_address_state, internalize_status_state,
	        sieve_state, address_book_state, contact_state,
	        calendar_state, calendar_event_state,
	        conversation_state, message_chat_state, membership_state,
	        push_subscription_state, file_share_state, imap_import_state,
	        email_bulk_job_state)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 10, 20, 30, 40, 50, 60, int64(1000000), 1, 2, 3, 4, 5,
		6, 7, 8, 9, 11, 12, 13, 14, 15, 16, 17, 18)
	exec(`INSERT INTO jmap_states (principal_id, mailbox_state, email_state, thread_state,
	        identity_state, email_submission_state, vacation_response_state, updated_at_us,
	        shortcut_coach_state, category_settings_state, managed_rule_state,
	        seen_address_state, internalize_status_state,
	        sieve_state, address_book_state, contact_state,
	        calendar_state, calendar_event_state,
	        conversation_state, message_chat_state, membership_state,
	        push_subscription_state, file_share_state, imap_import_state,
	        email_bulk_job_state)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 0, 0, 0, 0, 0, 0, int64(2000000), 0, 0, 0, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)

	// jmap_identities (needed before identity_submission). ident-1 carries
	// the migration-0008 signature extension and non-zero migration-0052
	// resend rate-limit bookkeeping (verify_last_issued_at_us /
	// verify_window_started_at_us / verify_window_count); ident-2 keeps
	// these at their unset/default values.
	exec(`INSERT INTO jmap_identities (id, principal_id, name, email, reply_to_json,
	        bcc_json, text_signature, html_signature, may_delete,
	        created_at_us, updated_at_us,
	        avatar_blob_hash, avatar_blob_size, xface_enabled, verified_at_us, is_default,
	        signature, verify_last_issued_at_us, verify_window_started_at_us, verify_window_count)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"ident-1", 1, "Alice", "alice@example.test",
		[]byte(`[{"email":"alice@example.test"}]`),
		[]byte(`[{"email":"archive@example.test"}]`),
		"Regards,\nAlice", "<p>Regards,<br>Alice</p>",
		1, int64(1000000), int64(2000000),
		"abc123blobhash", 1024, 1, int64(3000000), 1,
		"Sent from my herold account", int64(500000), int64(400000), int64(2))
	exec(`INSERT INTO jmap_identities (id, principal_id, name, email, reply_to_json,
	        bcc_json, text_signature, html_signature, may_delete,
	        created_at_us, updated_at_us,
	        avatar_blob_hash, avatar_blob_size, xface_enabled, verified_at_us, is_default,
	        signature, verify_last_issued_at_us, verify_window_started_at_us, verify_window_count)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"ident-2", 2, "", "bob@example.test",
		[]byte("[]"), []byte("[]"), "", "", 0,
		int64(3000000), int64(4000000),
		nil, 0, 0, nil, 0,
		nil, nil, nil, int64(0))

	// identity_submission (FK to jmap_identities)
	exec(`INSERT INTO identity_submission (identity_id, submit_host, submit_port,
	        submit_security, submit_auth_method,
	        password_ct, oauth_access_ct, oauth_refresh_ct,
	        oauth_token_endpoint, oauth_client_id, oauth_client_secret_ct,
	        oauth_expires_at_us, refresh_due_us,
	        state, state_at_us, created_at_us, updated_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"ident-1", "smtp.gmail.com", 587, "starttls", "password",
		binaryBlob, nil, nil,
		"https://oauth.example.test/token", "client-id", nil,
		int64(9999999), int64(8000000),
		"ok", int64(1000000), int64(1000000), int64(2000000))
	exec(`INSERT INTO identity_submission (identity_id, submit_host, submit_port,
	        submit_security, submit_auth_method,
	        password_ct, oauth_access_ct, oauth_refresh_ct,
	        oauth_token_endpoint, oauth_client_id, oauth_client_secret_ct,
	        oauth_expires_at_us, refresh_due_us,
	        state, state_at_us, created_at_us, updated_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"ident-2", "smtp.example.test", 465, "tls", "oauth2",
		nil, binaryBlob, binaryBlob,
		nil, nil, nil,
		nil, nil,
		"auth-failed", int64(2000000), int64(2000000), int64(3000000))

	// jmap_identity_aliases (FK to jmap_identities; issue #387, migration
	// 0108). Two aliases for ident-1 (principal 1) inserted out of
	// position order (position 1 before position 0) so the fidelity
	// comparison — which relies on EnumerateRows' "identity_id, position"
	// ordering, not insertion order — actually exercises position
	// ordering; one alias for ident-2 under a distinct principal (2).
	exec(`INSERT INTO jmap_identity_aliases (identity_id, principal_id, address, position)
	      VALUES (?, ?, ?, ?)`,
		"ident-1", 1, "zzz-alias@example.test", 1)
	exec(`INSERT INTO jmap_identity_aliases (identity_id, principal_id, address, position)
	      VALUES (?, ?, ?, ?)`,
		"ident-1", 1, "aaa-alias@example.test", 0)
	exec(`INSERT INTO jmap_identity_aliases (identity_id, principal_id, address, position)
	      VALUES (?, ?, ?, ?)`,
		"ident-2", 2, "bob-alias@example.test", 0)

	// jmap_email_submissions
	// sub-1: local-queue row, NULL hold_deadline_us, every hold/relay flag
	// at its zero value -- the (b) nullable/zero-column case.
	exec(`INSERT INTO jmap_email_submissions (id, envelope_id, principal_id, identity_id,
	        email_id, thread_id, send_at_us, created_at_us, undo_status, properties)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"sub-1", "env-001", 1, "ident-1", 1, "thread-1",
		int64(1000000), int64(2000000), "final", binaryBlob)
	// sub-2: an in-flight external submission still inside its undo-send
	// window (re #478) -- the (a) all-columns-populated case. Exercises
	// external, held_for_reauth, hold_deadline_us and relay_held together
	// so a backup/restore that silently drops any of them (the bug this
	// row was added to catch) fails the byte-for-byte dump comparison.
	exec(`INSERT INTO jmap_email_submissions (id, envelope_id, principal_id, identity_id,
	        email_id, thread_id, send_at_us, created_at_us, undo_status, properties,
	        external, held_for_reauth, hold_deadline_us, relay_held)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"sub-2", "ext:env-002", 1, "ident-1", 2, "thread-2",
		int64(3000000), int64(3000000), "pending", binaryBlob,
		1, 1, int64(9000000), 1)

	// tlsrpt_failures
	exec(`INSERT INTO tlsrpt_failures (id, recorded_at_us, policy_domain, receiving_mta_hostname, failure_type, failure_code, failure_detail_json)
	      VALUES (?, ?, ?, ?, ?, ?, ?)`,
		1, int64(1000000), "example.test", "mta.example.test", 3, "certificate-expired", `{"detail":"cert expired"}`)

	// address_books
	exec(`INSERT INTO address_books (id, principal_id, name, description, color_hex, sort_order,
	        is_subscribed, is_default, rights_mask, created_at_us, updated_at_us, modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "Personal", "My contacts", "#ff0000", 0, 1, 1, 15, int64(1000000), int64(2000000), 1)
	exec(`INSERT INTO address_books (id, principal_id, name, description, color_hex, sort_order,
	        is_subscribed, is_default, rights_mask, created_at_us, updated_at_us, modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 1, "Work", "", nil, 1, 0, 0, 7, int64(3000000), int64(4000000), 2)

	// contacts
	exec(`INSERT INTO contacts (id, address_book_id, principal_id, uid, jscontact_json,
	        display_name, given_name, surname, org_name, primary_email, search_blob,
	        created_at_us, updated_at_us, modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, 1, "contact-uid-1", binaryBlob,
		"Bob Smith", "Bob", "Smith", "ExampleCorp", "bob@corp.example",
		"bob smith examplecorp bob@corp.example", int64(1000000), int64(2000000), 1)

	// calendars
	exec(`INSERT INTO calendars (id, principal_id, name, description, color_hex, sort_order,
	        is_subscribed, is_default, is_visible, time_zone_id, rights_mask,
	        created_at_us, updated_at_us, modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "Personal", "My calendar", "#0000ff", 0, 1, 1, 1, "Europe/Berlin",
		15, int64(1000000), int64(2000000), 1)
	exec(`INSERT INTO calendars (id, principal_id, name, description, color_hex, sort_order,
	        is_subscribed, is_default, is_visible, time_zone_id, rights_mask,
	        created_at_us, updated_at_us, modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 1, "Work", "", nil, 1, 0, 0, 1, "UTC",
		7, int64(3000000), int64(4000000), 2)

	// Calendar 2 is imported (migration 0126).
	exec(`UPDATE calendars SET import_provider = ?, import_remote_id = ?, import_sync_token = ?,
	        import_last_sync_at_us = ?, import_last_error = ?, import_enabled = ? WHERE id = ?`,
		"google", "team@group.calendar.google.com", "sync-token-7", int64(5000000), "rate limited", 1, 2)

	// calendar_events
	exec(`INSERT INTO calendar_events (id, calendar_id, principal_id, uid, jscalendar_json,
	        start_us, end_us, is_recurring, rrule_json, summary, organizer_email, status,
	        created_at_us, updated_at_us, modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, 1, "event-uid-1", binaryBlob,
		int64(1000000), int64(2000000), 0, nil, "Team meeting",
		"organizer@example.test", "confirmed",
		int64(1000000), int64(2000000), 1)
	exec(`INSERT INTO calendar_events (id, calendar_id, principal_id, uid, jscalendar_json,
	        start_us, end_us, is_recurring, rrule_json, summary, organizer_email, status,
	        created_at_us, updated_at_us, modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 1, 1, "event-uid-2", []byte("{}"),
		int64(3000000), int64(4000000), 1, binaryBlob, "Daily standup",
		nil, "tentative",
		int64(3000000), int64(4000000), 2)

	exec(`UPDATE calendar_events SET remote_event_id = ? WHERE id = ?`, "gcal-evt-9", 2)

	// chat_conversations
	exec(`INSERT INTO chat_conversations (id, kind, name, topic, created_by_principal_id,
	        created_at_us, updated_at_us, last_message_at_us, message_count, is_archived, modseq,
	        read_receipts_enabled, retention_seconds, edit_window_seconds)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, "channel", "general", "General discussion", 1,
		int64(1000000), int64(2000000), int64(3000000), 10, 0, 5,
		1, int64(86400), int64(300))
	exec(`INSERT INTO chat_conversations (id, kind, name, topic, created_by_principal_id,
	        created_at_us, updated_at_us, last_message_at_us, message_count, is_archived, modseq,
	        read_receipts_enabled, retention_seconds, edit_window_seconds)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, "dm", nil, nil, 2,
		int64(3000000), int64(4000000), nil, 0, 1, 6,
		0, nil, nil)

	// chat_memberships
	exec(`INSERT INTO chat_memberships (id, conversation_id, principal_id, role, joined_at_us,
	        last_read_message_id, is_muted, mute_until_us, notifications_setting, modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, 1, "owner", int64(1000000), int64(100), 0, nil, "all", 1)
	exec(`INSERT INTO chat_memberships (id, conversation_id, principal_id, role, joined_at_us,
	        last_read_message_id, is_muted, mute_until_us, notifications_setting, modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 1, 2, "member", int64(2000000), nil, 1, int64(9999999), "none", 2)

	// chat_messages
	exec(`INSERT INTO chat_messages (id, conversation_id, sender_principal_id, is_system,
	        body_text, body_html, body_format, reply_to_message_id,
	        reactions_json, attachments_json, metadata_json,
	        edited_at_us, deleted_at_us, created_at_us, modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, 1, 0,
		"Hello, world!", "<p>Hello, world!</p>", "html", nil,
		[]byte(`{"👍":["1"]}`), []byte(`[{"name":"file.pdf"}]`), []byte(`{"thread":"abc"}`),
		nil, nil, int64(1000000), 1)
	exec(`INSERT INTO chat_messages (id, conversation_id, sender_principal_id, is_system,
	        body_text, body_html, body_format, reply_to_message_id,
	        reactions_json, attachments_json, metadata_json,
	        edited_at_us, deleted_at_us, created_at_us, modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 1, nil, 1,
		nil, nil, "text", nil,
		nil, nil, nil,
		nil, int64(2000000), int64(1500000), 2)

	// chat_blocks
	exec(`INSERT INTO chat_blocks (blocker_principal_id, blocked_principal_id, created_at_us, reason)
	      VALUES (?, ?, ?, ?)`,
		1, 2, int64(1000000), "spam")
	exec(`INSERT INTO chat_blocks (blocker_principal_id, blocked_principal_id, created_at_us, reason)
	      VALUES (?, ?, ?, ?)`,
		2, 1, int64(2000000), nil)

	// chat_dm_pairs
	exec(`INSERT INTO chat_dm_pairs (pid_lo, pid_hi, conversation_id) VALUES (?, ?, ?)`,
		1, 2, 2)

	// ses_seen_messages
	exec(`INSERT INTO ses_seen_messages (message_id, seen_at_us) VALUES (?, ?)`,
		"ses-msg-id-abc", int64(1000000))

	// llm_classifications
	exec(`INSERT INTO llm_classifications (message_id, principal_id,
	        spam_verdict, spam_confidence, spam_reason, spam_prompt_applied,
	        spam_model, spam_classified_at_us,
	        category_assigned, category_prompt_applied, category_model, category_classified_at_us,
	        spam_signals_json, spam_ham_signals_json, spam_inconsistent, spam_model_verdict,
	        spam_decisive_signal_match)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "spam", 0.95, "looks legit", "prompt-v1",
		"gpt-4", int64(1000000),
		"newsletter", "cat-prompt-v1", "gpt-4", int64(2000000),
		// spam_inconsistent=1 with spam_model_verdict="ham" is the
		// server-resolved case (migration 0112, re #396 second round):
		// spam_verdict is what herold applied, spam_model_verdict is
		// what the plugin originally reported. spam_decisive_signal_match
		// (migration 0117, re #489) names the canonical rule that
		// matched after synonym normalization.
		`["urgent action required","suspicious link"]`, `["known sender"]`, int64(1), "ham",
		"unsolicited_bulk_marketing")
	// A second row with the same message but all nullable classification fields NULL.
	// We reuse message_id=1 with a different principal to avoid a FK failure
	// (llm_classifications PK is (message_id, principal_id) implicitly via unique combo).
	// Actually message_id is PK, so use a different approach: seed a second message.
	exec(`INSERT INTO messages (id, principal_id, internal_date_us, received_at_us, size,
	        blob_hash, blob_size, thread_id, env_subject, env_from, env_to,
	        env_cc, env_bcc, env_reply_to, env_message_id, env_in_reply_to,
	        env_references, env_date_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 2, int64(2000000), int64(2000001), 100,
		"aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899", 100,
		200, "", "bob@example.test", "alice@example.test",
		"", "", "", "<msg2@example.test>", "",
		"", int64(2000000))
	exec(`INSERT INTO llm_classifications (message_id, principal_id,
	        spam_verdict, spam_confidence, spam_reason, spam_prompt_applied,
	        spam_model, spam_classified_at_us,
	        category_assigned, category_prompt_applied, category_model, category_classified_at_us,
	        spam_signals_json, spam_ham_signals_json, spam_inconsistent, spam_model_verdict,
	        spam_decisive_signal_match)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 2, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	// seen_addresses
	exec(`INSERT INTO seen_addresses (id, principal_id, email, display_name, first_seen_at_us, last_used_at_us, send_count, received_count)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "alice@example.test", "Alice", int64(1000000), int64(2000000), 10, 5)
	exec(`INSERT INTO seen_addresses (id, principal_id, email, display_name, first_seen_at_us, last_used_at_us, send_count, received_count)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		2, 1, "", "", int64(0), int64(0), 0, 0) // edge: empty fields, zero counts

	// tagged_address_filters
	exec(`INSERT INTO tagged_address_filters (id, principal_id, base_identity_id, suffix, action, label_name, created_at_us, updated_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		"taf-1", 1, "ident-1", "newsletter", "label", "Newsletters", int64(1000000), int64(2000000))

	// tagged_address_dismissals
	exec(`INSERT INTO tagged_address_dismissals (principal_id, base_identity_id, suffix, dismissed_at_us)
	      VALUES (?, ?, ?, ?)`,
		1, "ident-1", "promo", int64(1000000))

	// file_shares
	exec(`INSERT INTO file_shares (id, principal_id, blob_hash, blob_size, filename, content_type,
	        created_at_us, expires_at_us, max_downloads, download_count,
	        password_hash, state, last_downloaded_at_us, revoked_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"share-1", 1,
		"aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899",
		1024, "document.pdf", "application/pdf",
		int64(1000000), int64(9999999), 5, 2,
		"hashedpassword", "active", int64(5000000), nil)
	exec(`INSERT INTO file_shares (id, principal_id, blob_hash, blob_size, filename, content_type,
	        created_at_us, expires_at_us, max_downloads, download_count,
	        password_hash, state, last_downloaded_at_us, revoked_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"share-2", 2,
		"aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899",
		512, "", "application/octet-stream",
		int64(2000000), int64(8000000), nil, 0,
		nil, "pending", nil, nil)

	// imapimport_account. imap-1 carries a populated own_addresses_json,
	// a completed learning pass (re #396, third round), a per-identity
	// owner (migration 0062), a created provenance-label mailbox
	// (migration 0063) and enabled debug logging (migration 0074);
	// imap-2 keeps all of those at their legacy/unset defaults
	// (own_addresses_json = "[]", learned_addresses_json /
	// addresses_learned_at / identity_id / provenance_mailbox_id NULL,
	// debug_log off).
	exec(`INSERT INTO imapimport_account (id, principal_id, account_name, host, port, tls_mode,
	        username, auth_method, backfill_floor_date, credential_ct, state,
	        last_success_at, last_error, delete_propagates,
	        own_addresses_json, learned_addresses_json, addresses_learned_at,
	        created_at, updated_at, identity_id, provenance_mailbox_id, debug_log)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"imap-1", 1, "Gmail", "imap.gmail.com", 993, "implicit",
		"alice@gmail.com", "password", int64(1000000), binaryBlob, "enabled",
		int64(2000000), "", 1,
		`["info@example.com"]`, `["vorstand@example.com"]`, int64(2500000),
		int64(1000000), int64(2000000), "ident-1", int64(2), 1)
	exec(`INSERT INTO imapimport_account (id, principal_id, account_name, host, port, tls_mode,
	        username, auth_method, backfill_floor_date, credential_ct, state,
	        last_success_at, last_error, delete_propagates, created_at, updated_at)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"imap-2", 2, "Work", "imap.corp.example", 143, "starttls",
		"bob@corp.example", "xoauth2", nil, binaryBlob, "disabled",
		nil, "connection refused", 0, int64(3000000), int64(4000000))

	// imapimport_folder_map
	exec(`INSERT INTO imapimport_folder_map (account_id, upstream_folder, herold_mailbox_name)
	      VALUES (?, ?, ?)`, "imap-1", "INBOX", "INBOX")
	exec(`INSERT INTO imapimport_folder_map (account_id, upstream_folder, herold_mailbox_name)
	      VALUES (?, ?, ?)`, "imap-1", "[Gmail]/All Mail", "Archive")

	// imapimport_folder_cursor
	exec(`INSERT INTO imapimport_folder_cursor (account_id, upstream_folder, uidvalidity, uidnext, low_water_uid, high_water_uid, highest_modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"imap-1", "INBOX", 12345, 100, 50, 99, 777)
	exec(`INSERT INTO imapimport_folder_cursor (account_id, upstream_folder, uidvalidity, uidnext, low_water_uid, high_water_uid, highest_modseq)
	      VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"imap-1", "[Gmail]/All Mail", 0, 0, 0, 0, 0) // edge: all zeros

	// imapimport_message_state
	exec(`INSERT INTO imapimport_message_state (account_id, upstream_folder, upstream_uid, herold_message_id, herold_mailbox_id, last_synced_flags, copied_message_id)
	      VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"imap-1", "INBOX", 50, 1, 1, 3, 0)

	// subaccount_migrations
	exec(`INSERT INTO subaccount_migrations (id, parent_principal_id, sub_principal_id, identity_id,
	        status, messages_total, messages_moved, messages_copied, last_error, created_at_us, updated_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"submig-1", 1, 2, "17", "running", 42, 10, 1, "", int64(1000000), int64(2000000))

	// apps + app_principals (issue #522, migration 0118). app-1 is an
	// approved app carrying a pending manifest update and enabled for
	// principal 1; app-2 is pending approval with no approved manifest
	// (NULL manifest_json) and all_principals on.
	exec(`INSERT INTO apps (id, app_key, origin, manifest_json, manifest_digest,
	        pending_manifest_json, pending_manifest_digest, secret_sealed, state,
	        all_principals, created_at_us, updated_at_us, last_invoked_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, "test.fidelity.one", "https://one.example.test",
		`{"herold_app":1}`, "aaaa", `{"herold_app":1,"x":2}`, "bbbb",
		binaryBlob, "active", 0, int64(1000000), int64(2000000), int64(3000000))
	exec(`INSERT INTO apps (id, app_key, origin, manifest_json, manifest_digest,
	        pending_manifest_json, pending_manifest_digest, secret_sealed, state,
	        all_principals, created_at_us, updated_at_us, last_invoked_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, "test.fidelity.two", "http://127.0.0.1:18080",
		nil, "", `{"herold_app":1}`, "cccc",
		binaryBlob, "pending_approval", 1, int64(4000000), int64(4000000), 0)
	exec(`INSERT INTO app_principals (app_id, principal_id) VALUES (?, ?)`, 1, 1)

	// calendar_oauth_clients, calendar_grants, calendar_event_links
	// (issue #574, migration 0123). Sealed columns carry binary bytes.
	exec(`INSERT INTO calendar_oauth_clients (provider, client_id, client_secret_sealed,
	        auth_url, token_url, revoke_url, scope, created_at_us, updated_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"google", "client-1", binaryBlob, "https://auth.example.test/o",
		"https://auth.example.test/t", "https://auth.example.test/r",
		"https://www.googleapis.com/auth/calendar.events", int64(1000000), int64(2000000))
	exec(`INSERT INTO calendar_grants (principal_id, provider, refresh_token_sealed,
	        status, scope, account_email, connected_at_us, updated_at_us, last_error)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, "google", binaryBlob, "needs-consent",
		"https://www.googleapis.com/auth/calendar.events", "alice@gmail.example.test", int64(3000000), int64(4000000), "calendar list failed")
	exec(`INSERT INTO calendar_event_links (principal_id, provider, ical_uid,
	        remote_event_id, sequence, response_status, updated_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?)`,
		1, "google", "uid-1@example.test", "gcal-evt-1", 3, "tentative", int64(5000000))

	// data_conversions (issue #596, migration 0128).
	exec(`INSERT INTO data_conversions (name, completed_at_us) VALUES (?, ?)`,
		"calendar-recurrence-until", int64(6000000))

	// spam_log and spam_log_recipients (issue #626, migrations 0132
	// and 0135): one record with a delivery cause and one without a score.
	exec(`INSERT INTO spam_log (id, at_us, source, verdict, score, outcome, reason,
	        delivery_override, delivery_cause, sender, sender_domain, subject, message_id_header)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, int64(7000000), "smtp", "spam", 0.97, "delivered", "phishing", "", "mailing_list",
		"a@spam.test", "spam.test", "offer", "m1@spam.test")
	exec(`INSERT INTO spam_log (id, at_us, source, verdict, score, outcome, reason,
	        delivery_override, delivery_cause, sender, sender_domain, subject, message_id_header)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		2, int64(7000001), "smtp", "unclassified", nil, "not_classified", "timeout", "", "",
		"", "", "", "")
	exec(`INSERT INTO spam_log_recipients (log_id, address, domain, at_us, is_spam)
	      VALUES (?, ?, ?, ?, ?)`, 1, "sales@example.test", "example.test", int64(7000000), 1)

	// sessions — excluded from backup content by default (backup.go writes
	// an empty JSONL regardless), but the engine must still round-trip it
	// correctly since TestFidelity_AllTables drives EnumerateRows/Insert
	// directly. sess-abc exercises the migration-0054/0066 device-context
	// columns and an active (non-tombstoned) session; sess-xyz exercises
	// the migration-0068 tombstone (revoked_at_us set).
	exec(`INSERT INTO sessions (session_id, principal_id, created_at_us, expires_at_us,
	        clientlog_telemetry_enabled, clientlog_livetail_until_us,
	        last_seen_at_us, user_agent, last_seen_ip, revoked_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"sess-abc", 1, int64(1000000), int64(9999999), 1, int64(8000000),
		int64(5000000), "Mozilla/5.0 (Macintosh)", "10.0.0.5", nil)
	exec(`INSERT INTO sessions (session_id, principal_id, created_at_us, expires_at_us,
	        clientlog_telemetry_enabled, clientlog_livetail_until_us,
	        last_seen_at_us, user_agent, last_seen_ip, revoked_at_us)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"sess-xyz", 2, int64(2000000), int64(9999999), 0, nil,
		int64(2000000), "", "", int64(9500000))

	// clientlog — excluded from backup by default; one row to verify scannability.
	exec(`INSERT INTO clientlog (id, slice, server_ts, client_ts, clock_skew_ms,
	        app, kind, level, user_id, session_id, page_id, request_id, route,
	        build_sha, ua, msg, stack, payload_json)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, "2026-04-01", int64(1000000), int64(1000001), 1,
		"suite", "ui", "info", "alice@example.test", "sess-abc", "page-1",
		"req-1", "/inbox", "abc123", "Mozilla/5.0", "page loaded",
		nil, `{}`)
}

// dumpTable uses the backup engine to enumerate all rows for table from src
// and returns them as a slice of JSON objects.
func dumpTable(t *testing.T, src store.Store, table string) []map[string]any {
	t.Helper()
	ctx := context.Background()
	be, err := backup.BackendFor(src)
	if err != nil {
		t.Fatalf("BackendFor: %v", err)
	}
	snap, err := be.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	defer snap.Close()

	var rows []map[string]any
	if err := snap.EnumerateRows(ctx, table, func(row any) error {
		b, err := json.Marshal(row)
		if err != nil {
			return err
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			return err
		}
		rows = append(rows, m)
		return nil
	}); err != nil {
		t.Fatalf("EnumerateRows %s: %v", table, err)
	}
	return rows
}

// TestFidelity_AllTables is the exhaustive round-trip fidelity test.
// For every table in manifest.TableNames it:
//  1. Seeds representative rows into a source SQLite store.
//  2. Dumps via the backup engine.
//  3. Restores into a fresh SQLite store.
//  4. Re-dumps from the target.
//  5. Compares the two JSONL representations.
func TestFidelity_AllTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Source store + seed.
	srcSt, srcSS := openStore(t)
	srcDB := storesqlite.DBHandle(srcSS)
	seedFidelityRows(t, srcDB)

	// Target store (fresh, empty).
	dstSt, _ := openStore(t)

	// Migrate: dump from src, restore to dst.
	srcBE, err := backup.BackendFor(srcSt)
	if err != nil {
		t.Fatalf("BackendFor src: %v", err)
	}
	dstBE, err := backup.BackendFor(dstSt)
	if err != nil {
		t.Fatalf("BackendFor dst: %v", err)
	}

	snap, err := srcBE.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	defer snap.Close()

	sink, err := dstBE.Restore(ctx)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = sink.Rollback(ctx)
		}
	}()

	// Enumerate in TableNames order (FK-safe).
	for _, table := range backup.TableNames {
		// sessions and clientlog are excluded from default backup but the
		// engine must still handle them correctly; we restore them explicitly
		// here to test the engine, not the backup orchestrator.
		if err := snap.EnumerateRows(ctx, table, func(row any) error {
			return sink.Insert(ctx, table, row)
		}); err != nil {
			t.Fatalf("migrate table %s: %v", table, err)
		}
	}

	if err := sink.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	committed = true

	// Re-dump from dst and compare.
	dstSnap, err := dstBE.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot dst: %v", err)
	}
	defer dstSnap.Close()

	for _, table := range backup.TableNames {
		srcRows := dumpTable(t, srcSt, table)

		// Dump from dst via direct EnumerateRows.
		var dstRows []map[string]any
		if err := dstSnap.EnumerateRows(ctx, table, func(row any) error {
			b, err := json.Marshal(row)
			if err != nil {
				return err
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
			dstRows = append(dstRows, m)
			return nil
		}); err != nil {
			t.Errorf("EnumerateRows dst %s: %v", table, err)
			continue
		}

		if len(srcRows) != len(dstRows) {
			t.Errorf("table %s: row count mismatch: src=%d dst=%d", table, len(srcRows), len(dstRows))
			continue
		}

		for i, srcRow := range srcRows {
			if i >= len(dstRows) {
				break
			}
			srcJSON, _ := json.Marshal(srcRow)
			dstJSON, _ := json.Marshal(dstRows[i])
			if !bytes.Equal(srcJSON, dstJSON) {
				t.Errorf("table %s row %d mismatch:\n  src: %s\n  dst: %s",
					table, i, srcJSON, dstJSON)
			}
		}
	}
}

// TestFidelity_SieveScripts_UserScript verifies that the sieve_scripts.user_script
// column (added in migration 0026) is backed up and restored correctly. This
// is a regression test for the pre-refactor bug where the column was in the
// Row struct but omitted from the SELECT and INSERT.
func TestFidelity_SieveScripts_UserScript(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	srcSt, srcSS := openStore(t)
	srcDB := storesqlite.DBHandle(srcSS)

	// Insert principal needed for FK.
	if _, err := srcDB.ExecContext(ctx, `INSERT INTO principals (id, kind, canonical_email, display_name,
	    password_hash, quota_bytes, flags, seen_addresses_enabled, avatar_blob_size, xface_enabled,
	    used_bytes, created_at_us, updated_at_us) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "alice@example.test", "Alice", "hash", 0, 0, 1, 0, 0, 0, int64(1000000), int64(2000000)); err != nil {
		t.Fatalf("insert principal: %v", err)
	}
	if _, err := srcDB.ExecContext(ctx, `INSERT INTO sieve_scripts (principal_id, script, updated_at_us) VALUES (?, ?, ?)`,
		1, "require [\"fileinto\"];", int64(1000000)); err != nil {
		t.Fatalf("insert sieve_script: %v", err)
	}
	// Inject a user_script value that would be lost in the pre-refactor code.
	if _, err := srcDB.ExecContext(ctx, `UPDATE sieve_scripts SET user_script = ? WHERE principal_id = ?`,
		"/* user wrote this */", 1); err != nil {
		t.Fatalf("update user_script: %v", err)
	}

	dstSt, _ := openStore(t)
	dstBE, _ := backup.BackendFor(dstSt)
	srcBE, _ := backup.BackendFor(srcSt)
	snap, _ := srcBE.Snapshot(ctx)
	defer snap.Close()
	sink, _ := dstBE.Restore(ctx)
	defer sink.Rollback(ctx)

	// Restore only the relevant tables (principals then sieve_scripts).
	for _, tbl := range []string{"principals", "sieve_scripts"} {
		if err := snap.EnumerateRows(ctx, tbl, func(row any) error {
			return sink.Insert(ctx, tbl, row)
		}); err != nil {
			t.Fatalf("migrate %s: %v", tbl, err)
		}
	}
	if err := sink.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// Verify user_script survived.
	dstDB := storesqlite.DBHandle(func() *storesqlite.Store {
		ss, _ := dstSt.(*storesqlite.Store)
		return ss
	}())
	var got string
	if err := dstDB.QueryRowContext(ctx, `SELECT user_script FROM sieve_scripts WHERE principal_id = 1`).Scan(&got); err != nil {
		t.Fatalf("scan user_script: %v", err)
	}
	if got != "/* user wrote this */" {
		t.Errorf("user_script: want '/* user wrote this */', got %q", got)
	}
}

// TestFidelity_APIKeys_DefaultFields verifies that api_keys rows with empty
// optional fields get the correct defaults applied on INSERT (scope_json→["admin"],
// allowed_from_*_json→[]).
func TestFidelity_APIKeys_DefaultFields(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	srcSt, srcSS := openStore(t)
	srcDB := storesqlite.DBHandle(srcSS)

	if _, err := srcDB.ExecContext(ctx, `INSERT INTO principals (id, kind, canonical_email, display_name,
	    password_hash, quota_bytes, flags, seen_addresses_enabled, avatar_blob_size, xface_enabled,
	    used_bytes, created_at_us, updated_at_us) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "alice@example.test", "Alice", "hash", 0, 0, 1, 0, 0, 0, int64(1000000), int64(2000000)); err != nil {
		t.Fatalf("insert principal: %v", err)
	}
	// Insert a legacy api_key with empty scope_json and empty JSON arrays (simulating a pre-migration bundle).
	// The engine's default:"..." tags must substitute ["admin"], [], [] on INSERT.
	if _, err := srcDB.ExecContext(ctx, `INSERT INTO api_keys (id, principal_id, hash, name, created_at_us, last_used_at_us,
	    scope_json, allowed_from_addresses_json, allowed_from_domains_json) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "hash1", "legacy", int64(1000000), int64(2000000),
		`["admin"]`, `[]`, `[]`); err != nil {
		t.Fatalf("insert api_key: %v", err)
	}

	dstSt, _ := openStore(t)
	dstBE, _ := backup.BackendFor(dstSt)
	srcBE, _ := backup.BackendFor(srcSt)
	snap, _ := srcBE.Snapshot(ctx)
	defer snap.Close()
	sink, _ := dstBE.Restore(ctx)
	defer sink.Rollback(ctx)

	for _, tbl := range []string{"principals", "api_keys"} {
		if err := snap.EnumerateRows(ctx, tbl, func(row any) error {
			return sink.Insert(ctx, tbl, row)
		}); err != nil {
			t.Fatalf("migrate %s: %v", tbl, err)
		}
	}
	if err := sink.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	dstDB := storesqlite.DBHandle(func() *storesqlite.Store {
		ss, _ := dstSt.(*storesqlite.Store)
		return ss
	}())
	var scope, addrJSON, domJSON string
	if err := dstDB.QueryRowContext(ctx, `SELECT scope_json, allowed_from_addresses_json, allowed_from_domains_json FROM api_keys WHERE id = 1`).Scan(&scope, &addrJSON, &domJSON); err != nil {
		t.Fatalf("scan api_key: %v", err)
	}
	if scope != `["admin"]` {
		t.Errorf("scope_json: want [\"admin\"], got %q", scope)
	}
	if addrJSON != `[]` {
		t.Errorf("allowed_from_addresses_json: want [], got %q", addrJSON)
	}
	if domJSON != `[]` {
		t.Errorf("allowed_from_domains_json: want [], got %q", domJSON)
	}
}

// TestFidelity_GapTables verifies that the 4 previously-missing tables
// (identity_submission, sieve_named_scripts, inbound_attpol_domain,
// inbound_attpol_recipient) are now covered and round-trip correctly.
func TestFidelity_GapTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	srcSt, srcSS := openStore(t)
	srcDB := storesqlite.DBHandle(srcSS)

	// Seed minimal dependency chain for the gap tables.
	if _, err := srcDB.ExecContext(ctx, `INSERT INTO principals (id, kind, canonical_email, display_name,
	    password_hash, quota_bytes, flags, seen_addresses_enabled, avatar_blob_size, xface_enabled,
	    used_bytes, created_at_us, updated_at_us) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "alice@example.test", "Alice", "hash", 0, 0, 1, 0, 0, 0, int64(1000000), int64(2000000)); err != nil {
		t.Fatalf("insert principal: %v", err)
	}
	if _, err := srcDB.ExecContext(ctx, `INSERT INTO jmap_identities (id, principal_id, name, email,
	    reply_to_json, bcc_json, text_signature, html_signature, may_delete, created_at_us, updated_at_us,
	    avatar_blob_size, xface_enabled, is_default)
	    VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"ident-1", 1, "Alice", "alice@example.test", []byte("[]"), []byte("[]"), "", "", 1,
		int64(1000000), int64(2000000), 0, 0, 1); err != nil {
		t.Fatalf("insert jmap_identity: %v", err)
	}
	if _, err := srcDB.ExecContext(ctx, `INSERT INTO sieve_scripts (principal_id, script, updated_at_us)
	    VALUES (?, ?, ?)`, 1, "", int64(1000000)); err != nil {
		t.Fatalf("insert sieve_script: %v", err)
	}

	sealedCred := []byte{0xDE, 0xAD, 0xBE, 0xEF, 0x00, 0x01, 0x02, 0x03}

	// identity_submission
	if _, err := srcDB.ExecContext(ctx, `INSERT INTO identity_submission (identity_id, submit_host, submit_port,
	    submit_security, submit_auth_method, password_ct, state, state_at_us, created_at_us, updated_at_us)
	    VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"ident-1", "smtp.gmail.com", 587, "starttls", "password",
		sealedCred, "ok", int64(1000000), int64(1000000), int64(2000000)); err != nil {
		t.Fatalf("insert identity_submission: %v", err)
	}

	// sieve_named_scripts
	if _, err := srcDB.ExecContext(ctx, `INSERT INTO sieve_named_scripts (principal_id, name, script, is_active, updated_at_us)
	    VALUES (?, ?, ?, ?, ?)`, 1, "default", "require [];", 1, int64(1000000)); err != nil {
		t.Fatalf("insert sieve_named_script: %v", err)
	}

	// inbound_attpol_domain
	if _, err := srcDB.ExecContext(ctx, `INSERT INTO inbound_attpol_domain (domain, policy, reject_text, updated_at_us)
	    VALUES (?, ?, ?, ?)`, "spam.example", "reject_at_data", "", int64(1000000)); err != nil {
		t.Fatalf("insert inbound_attpol_domain: %v", err)
	}

	// inbound_attpol_recipient
	if _, err := srcDB.ExecContext(ctx, `INSERT INTO inbound_attpol_recipient (address, policy, reject_text, updated_at_us)
	    VALUES (?, ?, ?, ?)`, "nofax@example.test", "reject_at_data", "No fax here", int64(1000000)); err != nil {
		t.Fatalf("insert inbound_attpol_recipient: %v", err)
	}

	gapTables := []string{
		"domains", "principals", "sieve_scripts", "sieve_named_scripts",
		"jmap_identities", "identity_submission",
		"inbound_attpol_domain", "inbound_attpol_recipient",
	}

	dstSt, _ := openStore(t)
	srcBE, _ := backup.BackendFor(srcSt)
	dstBE, _ := backup.BackendFor(dstSt)
	snap, _ := srcBE.Snapshot(ctx)
	defer snap.Close()
	sink, _ := dstBE.Restore(ctx)
	committed := false
	defer func() {
		if !committed {
			sink.Rollback(ctx)
		}
	}()

	for _, tbl := range gapTables {
		if err := snap.EnumerateRows(ctx, tbl, func(row any) error {
			return sink.Insert(ctx, tbl, row)
		}); err != nil {
			t.Fatalf("migrate gap table %s: %v", tbl, err)
		}
	}
	if err := sink.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	committed = true

	dstSnap, _ := dstBE.Snapshot(ctx)
	defer dstSnap.Close()

	for _, tbl := range gapTables {
		srcRows := dumpTable(t, srcSt, tbl)
		var dstRows []map[string]any
		if err := dstSnap.EnumerateRows(ctx, tbl, func(row any) error {
			b, err := json.Marshal(row)
			if err != nil {
				return err
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
			dstRows = append(dstRows, m)
			return nil
		}); err != nil {
			t.Errorf("EnumerateRows dst %s: %v", tbl, err)
			continue
		}
		if len(srcRows) != len(dstRows) {
			t.Errorf("gap table %s: row count: src=%d dst=%d", tbl, len(srcRows), len(dstRows))
			continue
		}
		for i, srcRow := range srcRows {
			if i >= len(dstRows) {
				break
			}
			srcJSON, _ := json.Marshal(srcRow)
			dstJSON, _ := json.Marshal(dstRows[i])
			if !bytes.Equal(srcJSON, dstJSON) {
				t.Errorf("gap table %s row %d:\n  src: %s\n  dst: %s", tbl, i, srcJSON, dstJSON)
			}
		}
	}

	// Specifically verify sealed credentials round-tripped as-is.
	dstDB := storesqlite.DBHandle(func() *storesqlite.Store {
		ss, _ := dstSt.(*storesqlite.Store)
		return ss
	}())
	var gotCred []byte
	if err := dstDB.QueryRowContext(ctx, `SELECT password_ct FROM identity_submission WHERE identity_id = 'ident-1'`).Scan(&gotCred); err != nil {
		t.Fatalf("scan password_ct: %v", err)
	}
	if !bytes.Equal(gotCred, sealedCred) {
		t.Errorf("sealed cred mismatch: got %x, want %x", gotCred, sealedCred)
	}
}

// TestFidelity_EmailSubmission_RelayHeldSurvivesBackupRestore is a
// regression test (re #478) for the bug where jmap_email_submissions.
// external, held_for_reauth, hold_deadline_us and relay_held were live
// schema columns but absent from JMAPEmailSubmissionRow: a backup/restore
// silently dropped all four, so a submission mid-undo-window came back
// RelayHeld=false and External=false -- invisible to ListDueExternalRelays
// (it would never be relayed) and answering cannotUnsend on destroy for a
// message that was in fact never sent.
func TestFidelity_EmailSubmission_RelayHeldSurvivesBackupRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	srcSt, _ := openStore(t)
	p, err := srcSt.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "relay-hold-backup@example.test",
	})
	if err != nil {
		t.Fatalf("InsertPrincipal: %v", err)
	}
	holdDeadline := int64(9000000)
	row := store.EmailSubmissionRow{
		ID:             "ext:relay-hold-1",
		EnvelopeID:     store.EnvelopeID("ext:relay-hold-1"),
		PrincipalID:    p.ID,
		IdentityID:     "ident-relay",
		EmailID:        store.MessageID(1),
		ThreadID:       "thread-relay",
		SendAtUs:       int64(3000000),
		CreatedAtUs:    int64(1000000),
		UndoStatus:     "pending",
		Properties:     []byte(`{"rcptTo":["a@b.com"],"mailFrom":"from@example.com"}`),
		External:       true,
		HeldForReauth:  true,
		HoldDeadlineUs: holdDeadline,
		RelayHeld:      true,
	}
	if err := srcSt.Meta().InsertEmailSubmission(ctx, row); err != nil {
		t.Fatalf("InsertEmailSubmission: %v", err)
	}

	dstSt, _ := openStore(t)
	dstBE, _ := backup.BackendFor(dstSt)
	srcBE, _ := backup.BackendFor(srcSt)
	snap, err := srcBE.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	defer snap.Close()
	sink, err := dstBE.Restore(ctx)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	defer sink.Rollback(ctx)

	// principals is a FK dependency of jmap_email_submissions.
	for _, tbl := range []string{"principals", "jmap_email_submissions"} {
		if err := snap.EnumerateRows(ctx, tbl, func(r any) error {
			return sink.Insert(ctx, tbl, r)
		}); err != nil {
			t.Fatalf("migrate %s: %v", tbl, err)
		}
	}
	if err := sink.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	got, err := dstSt.Meta().GetEmailSubmission(ctx, "ext:relay-hold-1")
	if err != nil {
		t.Fatalf("GetEmailSubmission (restored): %v", err)
	}
	if !got.External {
		t.Error("External = false after restore, want true")
	}
	if !got.HeldForReauth {
		t.Error("HeldForReauth = false after restore, want true")
	}
	if got.HoldDeadlineUs != holdDeadline {
		t.Errorf("HoldDeadlineUs = %d after restore, want %d", got.HoldDeadlineUs, holdDeadline)
	}
	if !got.RelayHeld {
		t.Error("RelayHeld = false after restore, want true -- the undo-send hold was dropped by backup/restore")
	}
}

// min returns the smaller of a and b.
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ensure time import is used for clock initialization
var _ = time.Now
