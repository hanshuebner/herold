-- 0138_operator_access.sql -- the accounts a domain operator may have set
-- up (re #634). The flag 64 marks an account whose next gain in rights
-- resets its access. Where the server has a domain operator (admin flag 4
-- without super-admin flag 32), every account that is no super-admin
-- carries it: which of them the operator changed is not recorded.
-- An account that already is an operator holds a right only an operator of
-- the domain of its address could have reached: it carries the mark when
-- another operator holds that domain.
UPDATE principals
   SET flags = flags | 64
 WHERE (flags & 32) = 0
   AND EXISTS (SELECT 1 FROM principals o WHERE (o.flags & 4) <> 0 AND (o.flags & 32) = 0)
   AND (
     (flags & 4) = 0
     OR NOT EXISTS (SELECT 1 FROM grants g WHERE g.resource_kind = 'domain' AND g.level = 'operator'
                     AND g.subject_kind = 'principal' AND g.subject_id = principals.id)
     OR EXISTS (SELECT 1 FROM grants g WHERE g.resource_kind = 'domain' AND g.level = 'operator'
                 AND g.resource_id = substr(principals.canonical_email, instr(principals.canonical_email, '@') + 1)
                 AND NOT (g.subject_kind = 'principal' AND g.subject_id = principals.id)));
