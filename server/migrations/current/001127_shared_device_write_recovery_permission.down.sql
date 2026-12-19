DELETE FROM role_permission
WHERE permission_id IN (SELECT id FROM permission WHERE key = 'devicewrite:recover');
DELETE FROM permission WHERE key = 'devicewrite:recover';
