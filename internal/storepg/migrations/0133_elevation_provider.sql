-- 0133_elevation_provider.sql -- the OIDC provider an elevation came from
-- (REQ-AUTH-83). Empty for an elevation granted by a TOTP code. Removing
-- the provider, the link or its second-factor setting ends the elevations
-- that carry its name.
ALTER TABLE session_elevations ADD COLUMN provider TEXT NOT NULL DEFAULT '';
