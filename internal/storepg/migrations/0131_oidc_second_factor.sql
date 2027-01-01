-- 0131_oidc_second_factor.sql -- per-provider "counts as second factor"
-- setting and the accepted amr values (re #628, REQ-AUTH-44).
-- Mirrors storesqlite 0131.

ALTER TABLE oidc_providers ADD COLUMN second_factor BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE oidc_providers ADD COLUMN second_factor_amr TEXT NOT NULL DEFAULT '';
