-- Message research (REQ-ADM-306) lists submissions of all principals and
-- queue rows by creation time, and looks up the submission of a message.
CREATE INDEX idx_jmap_email_submissions_created
  ON jmap_email_submissions(created_at_us, id);
CREATE INDEX idx_jmap_email_submissions_email
  ON jmap_email_submissions(email_id);
CREATE INDEX idx_queue_created
  ON queue(created_at_us, id);
