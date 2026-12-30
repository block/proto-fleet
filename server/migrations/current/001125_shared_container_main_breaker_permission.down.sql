DELETE FROM role_permission WHERE permission_id IN (SELECT id FROM permission WHERE key = 'container:main_breaker');
DELETE FROM permission WHERE key = 'container:main_breaker';
