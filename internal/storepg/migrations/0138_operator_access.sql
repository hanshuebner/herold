-- 0138_operator_access.sql -- the accounts a domain operator may have set
-- up (re #634). The flag 64 marks an account whose next gain in rights
-- resets its access. Where the server has a domain operator (admin flag 4
-- without super-admin flag 32), every account that is no super-admin
-- carries it: which of them the operator changed is not recorded.
UPDATE principals
   SET flags = flags | 64
 WHERE (flags & 32) = 0
   AND EXISTS (SELECT 1 FROM principals o WHERE (o.flags & 4) <> 0 AND (o.flags & 32) = 0);
