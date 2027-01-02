-- name: InsertSharedConnection :exec
INSERT INTO shared_connections (id, connector_id, name, account_id, account_name, credential, key_header, binding,
    connected_by, confirmed_by, resource, access_sealed, refresh_sealed, scopes, status, problem, expires_at,
    refreshing_until, rev, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, '', $10, $11, $12, $13, $14, '', $15, 0, $16, $17, $18);

-- name: ListSharedConnections :many
SELECT * FROM shared_connections WHERE connector_id = $1 ORDER BY name;

-- name: ListSharedConnectionPlaces :many
SELECT p.connection_id, p.kind, p.place FROM shared_connection_places p
JOIN shared_connections s ON s.id = p.connection_id
WHERE s.connector_id = $1 ORDER BY p.connection_id, p.kind, p.place;

-- name: InsertSharedConnectionPlace :exec
INSERT INTO shared_connection_places (connection_id, kind, place) VALUES ($1, $2, $3);

-- name: DeleteSharedConnectionPlaces :exec
DELETE FROM shared_connection_places WHERE connection_id = $1;

-- name: ConfirmSharedConnection :execrows
UPDATE shared_connections SET confirmed_by = $1, confirmed_at = $2, updated_at = $3
WHERE id = $4 AND connector_id = $5 AND confirmed_at IS NULL;

-- A new credential of the same account, under the same id. A key does not say
-- whose it is, so an admin confirms the account again.
-- name: RenewSharedConnection :execrows
UPDATE shared_connections SET connected_by = $1, binding = $2, key_header = $3, resource = $4, access_sealed = $5,
    refresh_sealed = $6, scopes = $7, status = $8, expires_at = $9, rev = $10, updated_at = $11, refreshing_until = 0,
    problem = '', problem_at = NULL, confirmed_by = CASE WHEN credential = 'key' THEN '' ELSE confirmed_by END,
    confirmed_at = CASE WHEN credential = 'key' THEN NULL ELSE confirmed_at END
WHERE id = $12 AND connector_id = $13 AND credential = $14 AND account_id = $15;

-- name: DeleteSharedConnection :execrows
DELETE FROM shared_connections WHERE id = $1 AND connector_id = $2;

-- name: DeleteSharedConnectionsForConnector :execrows
DELETE FROM shared_connections WHERE connector_id = $1;

-- As for connector_connections.
-- name: ClaimSharedConnectionRefresh :execrows
UPDATE shared_connections SET refreshing_until = $1 WHERE id = $2 AND rev = $3 AND refreshing_until < $4;

-- name: SetSharedConnectionTokens :execrows
UPDATE shared_connections SET access_sealed = $1, refresh_sealed = $2, expires_at = $3, status = $4,
    refreshing_until = 0, rev = $5, updated_at = $6, problem = '', problem_at = NULL
WHERE id = $7 AND rev = $8;

-- name: SetSharedConnectionStatus :execrows
UPDATE shared_connections SET status = $1, refreshing_until = 0, updated_at = $2 WHERE id = $3 AND rev = $4;

-- name: SetSharedConnectionProblem :execrows
UPDATE shared_connections SET status = $1, problem = $2, problem_at = $3, refreshing_until = 0, updated_at = $4
WHERE id = $5 AND rev = $6;

-- name: GetConnectionChoice :one
SELECT connection_id FROM connection_choices WHERE connector_id = $1 AND subject = $2;

-- name: SetConnectionChoice :exec
INSERT INTO connection_choices (connector_id, subject, connection_id, updated_at) VALUES ($1, $2, $3, $4)
ON CONFLICT (connector_id, subject) DO UPDATE SET connection_id = excluded.connection_id, updated_at = excluded.updated_at;

-- name: DeleteConnectionChoice :exec
DELETE FROM connection_choices WHERE connector_id = $1 AND subject = $2;

-- name: DeleteConnectionChoicesForSubject :exec
DELETE FROM connection_choices WHERE subject = $1;

-- name: InsertSharedConnectionSignIn :exec
INSERT INTO shared_connection_sign_ins (state_hash, connector_id, connector_binding, person, verifier_sealed,
    redirect_uri, issuer, created_at, expires_at, name, places, connection_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12);

-- Single use, as connector_oauth_states.
-- name: TakeSharedConnectionSignIn :one
DELETE FROM shared_connection_sign_ins WHERE state_hash = $1 RETURNING *;

-- name: SweepSharedConnectionSignIns :execrows
DELETE FROM shared_connection_sign_ins WHERE expires_at < $1;
