-- 0135_spam_log_delivery_cause.sql -- why a message with a spam verdict
-- was delivered outside Junk, when no never-spam rule is named (re #626,
-- REQ-FILT-151). The Message-ID index of 0132 serves no query.

ALTER TABLE spam_log ADD COLUMN delivery_cause TEXT NOT NULL DEFAULT '';
DROP INDEX idx_spam_log_message;
