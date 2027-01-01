-- 0136_webhook_created_by.sql -- whose webhook it is (re #634). The
-- dispatcher hands a domain operator's webhook only mail within that
-- operator's reach. Rows an operator set up are found in the audit log:
-- the newest create or update by an account without super-admin
-- (flag 32). The rest are the super-admin's, 0.
ALTER TABLE webhooks ADD COLUMN created_by BIGINT NOT NULL DEFAULT 0;
UPDATE webhooks
   SET created_by = COALESCE((
       SELECT CAST(CASE WHEN a.actor_id ~ '^[0-9]+$' THEN a.actor_id ELSE '0' END AS BIGINT)
         FROM audit_log a
        WHERE a.actor_kind = 1
          AND a.action IN ('hook.create', 'hook.update')
          AND a.subject = 'webhook:' || webhooks.id
          AND NOT EXISTS (SELECT 1 FROM principals p
                           WHERE p.id = CAST(CASE WHEN a.actor_id ~ '^[0-9]+$' THEN a.actor_id ELSE '0' END AS BIGINT) AND (p.flags & 32) <> 0)
        ORDER BY a.id DESC
        LIMIT 1), 0);
