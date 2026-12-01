-- 0124_calendar_grant_email.sql -- the provider account's email address on
-- a calendar grant (issue #574, decision 6).
--
-- Google's events.import accepts an event only when the calendar owner is
-- its organizer or an attendee; the consent flow reads the account address
-- from the ID token and the grant stores it so the calendar plugin can name
-- it as an attendee. A grant with an empty address is reported as
-- needs-consent.

ALTER TABLE calendar_grants ADD COLUMN account_email TEXT NOT NULL DEFAULT '';
