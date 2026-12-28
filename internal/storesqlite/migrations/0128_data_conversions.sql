-- 0128_data_conversions.sql -- conversions of stored data that the server runs
-- in Go and has completed, so later starts skip them (re #596).

CREATE TABLE data_conversions (
  name            TEXT    NOT NULL PRIMARY KEY,
  completed_at_us INTEGER NOT NULL
) STRICT;
