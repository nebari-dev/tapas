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

-- A person's own connection: a row with no person (subject '', the shared
-- connection included) is never read here.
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

-- name: SetConnectorConnectionStatus :execrows
UPDATE connector_connections SET status = $1, refreshing_until = 0, updated_at = $2 WHERE id = $3;

-- What went wrong with the vendor, and when; releases the refresh claim.
-- name: SetConnectorConnectionProblem :execrows
UPDATE connector_connections SET status = $1, problem = $2, problem_at = $3, refreshing_until = 0, updated_at = $4
WHERE id = $5;

-- One check at a time per connection, across replicas: it wins when the
-- last one was before $3.
-- name: ClaimConnectorCheck :execrows
UPDATE connector_connections SET checked_at = $1 WHERE id = $2 AND checked_at < $3;

-- name: DeleteConnectorConnection :execrows
DELETE FROM connector_connections WHERE connector_id = $1 AND subject = $2 AND subject <> '';

-- name: DeleteConnectorConnectionsForConnector :execrows
DELETE FROM connector_connections WHERE connector_id = $1;

-- name: DeleteConnectorConnectionsForSubject :execrows
DELETE FROM connector_connections WHERE subject = $1 AND subject <> '';

-- name: InsertConnectorOAuthState :exec
INSERT INTO connector_oauth_states (state_hash, connector_id, connector_binding, person, verifier_sealed,
    redirect_uri, issuer, created_at, expires_at, shared, shared_groups)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- Single use: the row is gone once read. The caller checks person and expiry.
-- name: TakeConnectorOAuthState :one
DELETE FROM connector_oauth_states WHERE state_hash = $1 RETURNING *;

-- name: SweepConnectorOAuthStates :execrows
DELETE FROM connector_oauth_states WHERE expires_at < $1;

-- A connector's shared connection: the row with no person marked shared. A
-- new credential replaces the old one under a new id, clears what went
-- wrong before and records no vendor account: it is no person's.
-- name: UpsertSharedConnectorConnection :exec
INSERT INTO connector_connections (id, connector_id, subject, connected_by, resource, access_sealed, refresh_sealed,
    scopes, status, expires_at, refreshing_until, rev, created_at, updated_at, shared, shared_groups, credential, key_header)
VALUES ($1, $2, '', $3, $4, $5, $6, $7, $8, $9, 0, $10, $11, $12, TRUE, $13, $14, $15)
ON CONFLICT (connector_id, subject) DO UPDATE SET id = excluded.id, connected_by = excluded.connected_by,
    resource = excluded.resource, access_sealed = excluded.access_sealed, refresh_sealed = excluded.refresh_sealed,
    scopes = excluded.scopes, status = excluded.status, expires_at = excluded.expires_at, refreshing_until = 0,
    rev = excluded.rev, created_at = excluded.created_at, updated_at = excluded.updated_at,
    account_team = '', account_user = '', problem = '', problem_at = NULL, checked_at = 0,
    shared = TRUE, shared_groups = excluded.shared_groups, credential = excluded.credential,
    key_header = excluded.key_header, use_shared = FALSE;

-- name: GetSharedConnectorConnection :one
SELECT * FROM connector_connections WHERE connector_id = $1 AND subject = '' AND shared;

-- name: SetSharedConnectorGroups :execrows
UPDATE connector_connections SET shared_groups = $1, updated_at = $2 WHERE connector_id = $3 AND subject = '' AND shared;

-- name: DeleteSharedConnectorConnection :execrows
DELETE FROM connector_connections WHERE connector_id = $1 AND subject = '' AND shared;

-- A person's choice that their calls use the connector's shared connection
-- rather than their own; kept on their own connection.
-- name: SetConnectorConnectionUseShared :execrows
UPDATE connector_connections SET use_shared = $1, updated_at = $2 WHERE connector_id = $3 AND subject = $4 AND subject <> '';
