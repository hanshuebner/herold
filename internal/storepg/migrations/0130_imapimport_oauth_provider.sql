-- 0130_imapimport_oauth_provider.sql -- the [imap_import.oauth.<provider>]
-- entry whose consent flow issued an import's refresh token (re #602). The
-- empty string means no consent flow has run for the row.

ALTER TABLE imapimport_account ADD COLUMN oauth_provider TEXT NOT NULL DEFAULT '';

-- errored_migrating marks an account that reached errored during the
-- complete-migration cutover, so that a repair resumes the cutover.
ALTER TABLE imapimport_account ADD COLUMN errored_migrating BOOLEAN NOT NULL DEFAULT FALSE;
