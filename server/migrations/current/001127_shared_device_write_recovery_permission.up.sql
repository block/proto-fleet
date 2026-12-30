-- Seed the catalog before organization creation can seed built-in roles.
-- Startup reconciliation grants this permission to built-in owners.
INSERT INTO permission (key, description)
VALUES ('devicewrite:recover', 'Inspect and clear blocking operations across the organization. Device commands can still finish after clearing. Requires a browser session.')
ON CONFLICT (key) DO NOTHING;
