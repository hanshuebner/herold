-- Message research (REQ-ADM-306) pages the messages of all principals by
-- (received_at_us, id).
CREATE INDEX idx_messages_received_at
  ON messages(received_at_us, id);
