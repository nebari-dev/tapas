-- name: UpsertConnectorConnection :exec
INSERT INTO connector_connections (id, connector_id, subject, connected_by, resource, access_sealed, refresh_sealed,
    scopes, status, expires_at, refreshing_until, rev, created_at, updated_at, account_team, account_user)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 0, $11, $12, $13, $14, $15)
ON CONFLICT (connector_id, subject) DO UPDATE SET id = excluded.id, connected_by = excluded.connected_by,
    resource = excluded.resource, access_sealed = excluded.access_sealed, refresh_sealed = excluded.refresh_sealed,
    scopes = excluded.scopes, status = excluded.status, expires_at = excluded.expires_at, refreshing_until = 0,
    rev = excluded.rev, created_at = excluded.created_at, updated_at = excluded.updated_at,
    account_team = excluded.account_team, account_user = excluded.account_user;

-- Takes the connector's row lock, so an admin's change waits for a
-- connection being stored (and then removes it) or makes it fail.
-- name: LockConnector :execrows
UPDATE connectors SET rev = rev WHERE id = $1;

-- Every connection is one person's own: a stray row with no person (subject
-- '') is never read.
-- name: GetConnectorConnection :one
SELECT * FROM connector_connections WHERE connector_id = $1 AND subject = $2 AND subject <> '';

-- name: GetConnectorConnectionByID :one
SELECT * FROM connector_connections WHERE id = $1;

-- name: ListConnectorConnectionsForSubject :many
SELECT * FROM connector_connections WHERE subject = $1 AND subject <> '' ORDER BY connector_id;

-- name: ListConnectorConnectionsForConnector :many
SELECT * FROM connector_connections WHERE connector_id = $1 AND subject <> '' ORDER BY subject;

-- The active connections made with one vendor account; a connection made
-- without one ('') is never found.
-- name: ListConnectorConnectionsForAccount :many
SELECT * FROM connector_connections
WHERE connector_id = $1 AND account_team = $2 AND account_user = $3 AND status = $4
    AND account_team <> '' AND account_user <> '' AND subject <> ''
ORDER BY subject;

-- One caller wins the right to refresh until refreshing_until.
-- name: ClaimConnectorRefresh :execrows
UPDATE connector_connections SET refreshing_until = $1 WHERE id = $2 AND rev = $3 AND refreshing_until < $4;

-- Guarded by rev, so a refresh never overwrites a newer connection.
-- A refresh that worked clears what went wrong before.
-- name: SetConnectorTokens :execrows
UPDATE connector_connections SET access_sealed = $1, refresh_sealed = $2, expires_at = $3, status = $4,
    refreshing_until = 0, rev = $5, updated_at = $6, problem = '', problem_at = NULL
WHERE id = $7 AND rev = $8;

-- Guarded by rev too: what an old refresh learned says nothing of a newer
-- connection.
-- name: SetConnectorConnectionStatus :execrows
UPDATE connector_connections SET status = $1, refreshing_until = 0, updated_at = $2 WHERE id = $3 AND rev = $4;

-- What went wrong with the vendor, and when; releases the refresh claim.
-- name: SetConnectorConnectionProblem :execrows
UPDATE connector_connections SET status = $1, problem = $2, problem_at = $3, refreshing_until = 0, updated_at = $4
WHERE id = $5 AND rev = $6;

-- One check at a time per connection, across replicas: it wins when the
-- last one was before $3.
-- name: ClaimConnectorCheck :execrows
UPDATE connector_connections SET checked_at = $1 WHERE id = $2 AND checked_at < $3;

-- name: DeleteConnectorConnection :execrows
DELETE FROM connector_connections WHERE connector_id = $1 AND subject = $2;

-- name: DeleteConnectorConnectionsForConnector :execrows
DELETE FROM connector_connections WHERE connector_id = $1;

-- name: DeleteConnectorConnectionsForSubject :execrows
DELETE FROM connector_connections WHERE subject = $1 AND subject <> '';

-- name: InsertConnectorOAuthState :exec
INSERT INTO connector_oauth_states (state_hash, connector_id, connector_binding, person, verifier_sealed,
    redirect_uri, issuer, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- Single use: the row is gone once read. The caller checks person and expiry.
-- name: TakeConnectorOAuthState :one
DELETE FROM connector_oauth_states WHERE state_hash = $1 RETURNING *;

-- name: SweepConnectorOAuthStates :execrows
DELETE FROM connector_oauth_states WHERE expires_at < $1;
