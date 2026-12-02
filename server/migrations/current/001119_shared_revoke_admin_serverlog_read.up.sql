DELETE FROM role_permission AS rp
USING role AS r, permission AS p
WHERE rp.role_id = r.id
  AND rp.permission_id = p.id
  AND r.builtin_key = 'ADMIN'
  AND p.key = 'serverlog:read';
