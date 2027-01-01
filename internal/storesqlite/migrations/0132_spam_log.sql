-- 0132_spam_log.sql -- one record per classified message, for the spam
-- statistics and log (re #626, REQ-FILT-150..156). Records reference no
-- message or principal, so they outlive both until the retention sweep.

CREATE TABLE spam_log (
  id                INTEGER PRIMARY KEY AUTOINCREMENT,
  at_us             INTEGER NOT NULL,
  source            TEXT NOT NULL,
  verdict           TEXT NOT NULL,
  score             REAL,
  outcome           TEXT NOT NULL,
  reason            TEXT NOT NULL,
  delivery_override TEXT NOT NULL,
  sender            TEXT NOT NULL,
  sender_domain     TEXT NOT NULL,
  subject           TEXT NOT NULL,
  message_id_header TEXT NOT NULL
);

CREATE TABLE spam_log_recipients (
  log_id  INTEGER NOT NULL REFERENCES spam_log(id) ON DELETE CASCADE,
  address TEXT NOT NULL,
  domain  TEXT NOT NULL,
  at_us   INTEGER NOT NULL,
  is_spam INTEGER NOT NULL,
  PRIMARY KEY (log_id, address)
);

-- Newest-first paging and the retention sweep.
CREATE INDEX idx_spam_log_time ON spam_log(at_us, id);
-- Per-day counts, answered from the index.
CREATE INDEX idx_spam_log_time_outcome ON spam_log(at_us, outcome);
-- Top sender domains and score distribution, answered from the index.
CREATE INDEX idx_spam_log_verdict ON spam_log(verdict, at_us, sender_domain, score);
-- Filtered log pages.
CREATE INDEX idx_spam_log_outcome ON spam_log(outcome, at_us, id);
CREATE INDEX idx_spam_log_sender ON spam_log(sender_domain, at_us, id);
-- Merging the local copies of one message.
CREATE INDEX idx_spam_log_message ON spam_log(message_id_header, at_us);

CREATE INDEX idx_spam_log_rcpt_top ON spam_log_recipients(is_spam, at_us, address, domain);
CREATE INDEX idx_spam_log_rcpt_address ON spam_log_recipients(address, at_us, log_id);
