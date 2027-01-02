-- +goose Up
-- A connector's shared connection: one account an admin connected once for
-- the groups that may use it, next to people's own connections. It is the
-- connection row whose shared is TRUE and whose subject is '' (so no
-- person's read, list or removal ever finds it, as none finds a row with no
-- person); at most one per connector. shared_groups is a JSON array of the
-- groups whose members may use it. credential is how it was made: oauth (an
-- admin's sign-in, refreshed like anyone's) or key (a key the service gave,
-- in access_sealed, never refreshed). key_header is the header a key is sent
-- in, '' for Authorization: Bearer. use_shared is set on a person's own
-- connection when they chose that their calls use the shared one instead.
ALTER TABLE connector_connections ADD COLUMN shared BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE connector_connections ADD COLUMN shared_groups TEXT NOT NULL DEFAULT '[]';
ALTER TABLE connector_connections ADD COLUMN credential TEXT NOT NULL DEFAULT 'oauth';
ALTER TABLE connector_connections ADD COLUMN key_header TEXT NOT NULL DEFAULT '';
ALTER TABLE connector_connections ADD COLUMN use_shared BOOLEAN NOT NULL DEFAULT FALSE;
-- A sign-in an admin started for the shared connection, with its groups.
ALTER TABLE connector_oauth_states ADD COLUMN shared BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE connector_oauth_states ADD COLUMN shared_groups TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE connector_oauth_states DROP COLUMN shared_groups;
ALTER TABLE connector_oauth_states DROP COLUMN shared;
ALTER TABLE connector_connections DROP COLUMN use_shared;
ALTER TABLE connector_connections DROP COLUMN key_header;
ALTER TABLE connector_connections DROP COLUMN credential;
ALTER TABLE connector_connections DROP COLUMN shared_groups;
ALTER TABLE connector_connections DROP COLUMN shared;
