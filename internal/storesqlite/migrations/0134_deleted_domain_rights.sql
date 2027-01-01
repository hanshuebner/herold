-- 0134_deleted_domain_rights.sql -- rights and keys of domains that no
-- longer exist (re #634). Deleting a domain removes them; this removes
-- the ones left by earlier deletions.
DELETE FROM grants
 WHERE resource_kind = 'domain'
   AND lower(resource_id) NOT IN (SELECT lower(name) FROM domains);
DELETE FROM oidc_claim_mapping_rules
 WHERE resource_kind = 'domain'
   AND lower(resource_id) NOT IN (SELECT lower(name) FROM domains);
DELETE FROM dkim_keys
 WHERE lower(domain) NOT IN (SELECT lower(name) FROM domains);
