-- 0125_calendar_link_response_status.sql -- the owner's answer on a calendar
-- event link (issue #574, decision 5).
--
-- Accept / Tentative on the invitation card write the event into the
-- connected calendar with the account's attendee status; the link stores
-- that status so an auto-synced update keeps the user's answer. An empty
-- value means no answer was given (the remote status is needsAction).

ALTER TABLE calendar_event_links ADD COLUMN response_status TEXT NOT NULL DEFAULT '';
