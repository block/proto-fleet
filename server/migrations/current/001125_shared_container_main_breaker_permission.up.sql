-- CT1 main circuit breaker control (open, close). Startup reconciliation
-- grants it to SUPER_ADMIN and seeds it for new ADMIN roles; existing ADMIN
-- roles receive it here. FIELD_TECH and custom roles receive it only when
-- granted explicitly.
INSERT INTO permission (key, description) VALUES
    ('container:main_breaker', 'Open or close a CT1 container''s main circuit breaker. Opening it removes power from every module without stopping mining first.')
ON CONFLICT (key) DO NOTHING;
INSERT INTO role_permission (role_id, permission_id)
SELECT r.id, p.id FROM role r CROSS JOIN permission p
WHERE r.builtin_key = 'ADMIN' AND r.deleted_at IS NULL AND p.key = 'container:main_breaker'
ON CONFLICT (role_id, permission_id) DO NOTHING;
