-- 0129_external_account_refused.sql -- the refused sign-in of an external
-- account and its push counter (re #607). refused_since_us is the time of the
-- transition to refused; 0 means the sign-in is not refused. Calendar grants
-- that need consent and submissions in state auth-failed start as refused.
-- IMAP imports start as not refused and are marked by the next refused sign-in.

ALTER TABLE calendar_grants ADD COLUMN refused_since_us BIGINT NOT NULL DEFAULT 0;
ALTER TABLE identity_submission ADD COLUMN refused_since_us BIGINT NOT NULL DEFAULT 0;
ALTER TABLE imapimport_account ADD COLUMN refused_since_us BIGINT NOT NULL DEFAULT 0;
ALTER TABLE jmap_states ADD COLUMN external_account_state BIGINT NOT NULL DEFAULT 0;

UPDATE calendar_grants SET refused_since_us = updated_at_us
 WHERE status = 'needs-consent' OR account_email = ''
    OR position(' https://www.googleapis.com/auth/calendar.calendarlist.readonly ' in ' ' || scope || ' ') = 0;
UPDATE identity_submission SET refused_since_us = state_at_us
 WHERE state = 'auth-failed';
