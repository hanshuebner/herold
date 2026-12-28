-- 0127_calendar_grant_error.sql -- the last import failure of a calendar
-- grant that concerns no single calendar (issue #595). Mirrors storesqlite 0127.
-- The text is shown to the user; empty means no failure.

ALTER TABLE calendar_grants ADD COLUMN last_error TEXT NOT NULL DEFAULT '';
