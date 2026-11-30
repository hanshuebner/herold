-- 0123_calendar_google.sql -- calendar OAuth client, per-principal
-- calendar grants and iCalendar-UID event links (issue #574).
-- Mirrors storepg 0123.
--
-- calendar_oauth_clients holds the admin-configured OAuth client for an
-- external calendar provider (one row per provider, e.g. "google"); the
-- client secret is sealed by the caller (internal/secrets).
--
-- calendar_grants holds one per-principal grant per provider: the sealed
-- refresh token and its status (active | needs-consent).
--
-- calendar_event_links maps an iCalendar UID to the provider's event id
-- for a principal, with the last synced SEQUENCE. Removing a principal
-- removes its grants and links.

CREATE TABLE calendar_oauth_clients (
  provider             TEXT    NOT NULL PRIMARY KEY,
  client_id            TEXT    NOT NULL DEFAULT '',
  client_secret_sealed BLOB    NOT NULL DEFAULT x'',
  auth_url             TEXT    NOT NULL DEFAULT '',
  token_url            TEXT    NOT NULL DEFAULT '',
  revoke_url           TEXT    NOT NULL DEFAULT '',
  scope                TEXT    NOT NULL DEFAULT '',
  created_at_us        INTEGER NOT NULL DEFAULT 0,
  updated_at_us        INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE calendar_grants (
  principal_id         INTEGER NOT NULL REFERENCES principals(id) ON DELETE CASCADE,
  provider             TEXT    NOT NULL,
  refresh_token_sealed BLOB    NOT NULL DEFAULT x'',
  status               TEXT    NOT NULL DEFAULT 'active',
  scope                TEXT    NOT NULL DEFAULT '',
  connected_at_us      INTEGER NOT NULL DEFAULT 0,
  updated_at_us        INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (principal_id, provider)
) STRICT;

CREATE TABLE calendar_event_links (
  principal_id    INTEGER NOT NULL REFERENCES principals(id) ON DELETE CASCADE,
  provider        TEXT    NOT NULL,
  ical_uid        TEXT    NOT NULL,
  remote_event_id TEXT    NOT NULL DEFAULT '',
  sequence        INTEGER NOT NULL DEFAULT 0,
  updated_at_us   INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (principal_id, provider, ical_uid)
) STRICT;
