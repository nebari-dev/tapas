-- +goose Up
-- How the last real exchange with a connector's vendor went, so the
-- connected-accounts page says whether a connection works rather than only
-- that it exists. connector_connections.problem is '' while it works, or
-- why it did not the last time: invalid_grant or no_refresh_token (the
-- vendor refused the person's grant), client_rejected (a refresh was
-- refused with invalid_client or unauthorized_client: it was made with
-- client settings the vendor no longer takes), unavailable (the vendor did
-- not answer, or answered a server error or another refusal that may
-- pass). problem_at is when it was last seen, NULL with none. checked_at is
-- the last time the person asked for a check (0 for never), so checks are
-- rate limited across replicas. connectors.client_rejected_at is when the
-- vendor started refusing the connector's own OAuth client (a sign-in's
-- code exchange, or every connection, refused with invalid_client or
-- unauthorized_client), NULL while it is not: only an admin can fix that.
ALTER TABLE connector_connections ADD COLUMN problem TEXT NOT NULL DEFAULT '';
ALTER TABLE connector_connections ADD COLUMN problem_at BIGINT;
ALTER TABLE connector_connections ADD COLUMN checked_at BIGINT NOT NULL DEFAULT 0;
ALTER TABLE connectors ADD COLUMN client_rejected_at BIGINT;

-- +goose Down
ALTER TABLE connectors DROP COLUMN client_rejected_at;
ALTER TABLE connector_connections DROP COLUMN checked_at;
ALTER TABLE connector_connections DROP COLUMN problem_at;
ALTER TABLE connector_connections DROP COLUMN problem;
