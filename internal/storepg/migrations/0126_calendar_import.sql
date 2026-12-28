-- 0126_calendar_import.sql -- import source of a calendar and the provider
-- event id of an imported event (issue #594). Mirrors storesqlite 0126.
--
-- A calendar with a non-empty import_provider is imported from the calendar
-- grant (principal_id, import_provider); import_remote_id is the provider's
-- calendar id. Deleting a grant removes its imported calendars in the store
-- transaction, which appends the change-feed rows.

ALTER TABLE calendars ADD COLUMN import_provider        TEXT    NOT NULL DEFAULT '';
ALTER TABLE calendars ADD COLUMN import_remote_id       TEXT    NOT NULL DEFAULT '';
ALTER TABLE calendars ADD COLUMN import_sync_token      TEXT    NOT NULL DEFAULT '';
ALTER TABLE calendars ADD COLUMN import_last_sync_at_us BIGINT   NOT NULL DEFAULT 0;
ALTER TABLE calendars ADD COLUMN import_last_error      TEXT    NOT NULL DEFAULT '';
ALTER TABLE calendars ADD COLUMN import_enabled         BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE calendar_events ADD COLUMN remote_event_id  TEXT    NOT NULL DEFAULT '';

CREATE UNIQUE INDEX idx_calendars_import
  ON calendars(principal_id, import_provider, import_remote_id)
  WHERE import_provider <> '';
CREATE UNIQUE INDEX idx_calendar_events_remote
  ON calendar_events(calendar_id, remote_event_id)
  WHERE remote_event_id <> '';
CREATE INDEX idx_calendar_events_principal_uid
  ON calendar_events(principal_id, uid);
CREATE INDEX idx_calendar_event_links_remote
  ON calendar_event_links(principal_id, provider, remote_event_id)
  WHERE remote_event_id <> '';
