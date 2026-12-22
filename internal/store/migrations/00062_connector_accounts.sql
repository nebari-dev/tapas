-- +goose Up
-- The vendor account a connection was made with, as the vendor's token
-- endpoint named it when the person signed in (Slack: team.id and the
-- user id), '' when it named none. Only Tapas's own code exchange writes
-- it, so it says which Slack user a Tapas person is; a message never does.
-- A refresh keeps it; disconnecting deletes the row and with it the
-- mapping. Connections made before this migration have none until they are
-- connected again.
ALTER TABLE connector_connections ADD COLUMN account_team TEXT NOT NULL DEFAULT '';
ALTER TABLE connector_connections ADD COLUMN account_user TEXT NOT NULL DEFAULT '';
CREATE INDEX connector_connections_account ON connector_connections (connector_id, account_team, account_user);

-- +goose Down
DROP INDEX connector_connections_account;
ALTER TABLE connector_connections DROP COLUMN account_user;
ALTER TABLE connector_connections DROP COLUMN account_team;
