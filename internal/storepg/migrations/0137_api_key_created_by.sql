-- 0137_api_key_created_by.sql -- who made a key for someone else
-- (re #634). A key a domain operator made for another account signs in
-- while the operator reaches that account. The audit log names the maker;
-- keys of the account itself and of a super-admin (flag 32) stay at 0.
ALTER TABLE api_keys ADD COLUMN created_by BIGINT NOT NULL DEFAULT 0;
UPDATE api_keys
   SET created_by = COALESCE((
       SELECT CAST(CASE WHEN a.actor_id ~ '^[0-9]+$' THEN a.actor_id ELSE '0' END AS BIGINT)
         FROM audit_log a
        WHERE a.actor_kind = 1
          AND a.action = 'apikey.create'
          AND a.subject = 'apikey:' || api_keys.id
          AND CAST(CASE WHEN a.actor_id ~ '^[0-9]+$' THEN a.actor_id ELSE '0' END AS BIGINT) <> api_keys.principal_id
          AND NOT EXISTS (SELECT 1 FROM principals p
                           WHERE p.id = CAST(CASE WHEN a.actor_id ~ '^[0-9]+$' THEN a.actor_id ELSE '0' END AS BIGINT) AND (p.flags & 32) <> 0)
        ORDER BY a.id DESC
        LIMIT 1), 0);
