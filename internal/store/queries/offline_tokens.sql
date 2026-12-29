-- A collection replaces the person's row whole: new rev, new gen, no lease.
-- name: UpsertOfflineToken :exec
INSERT INTO person_offline_tokens (person, sealed, rev, gen, collected_at, updated_at, refreshing_until)
VALUES ($1, $2, $3, $4, $5, $6, 0)
ON CONFLICT (person) DO UPDATE SET sealed = excluded.sealed, rev = excluded.rev, gen = excluded.gen,
    collected_at = excluded.collected_at, updated_at = excluded.updated_at, refreshing_until = 0;

-- name: GetOfflineToken :one
SELECT * FROM person_offline_tokens WHERE person = $1;

-- Compare-and-swap on rev: keeps gen and collected_at, clears the lease.
-- name: RotateOfflineToken :execrows
UPDATE person_offline_tokens SET sealed = $1, rev = $2, updated_at = $3, refreshing_until = 0
WHERE person = $4 AND rev = $5;

-- Clears the lease where the row still has rev; Lease is in offline_tokens.go,
-- as its clock is the engine's own (nowMillisSQL).
-- name: ReleaseOfflineToken :exec
UPDATE person_offline_tokens SET refreshing_until = 0 WHERE person = $1 AND rev = $2;

-- name: DeleteOfflineToken :execrows
DELETE FROM person_offline_tokens WHERE person = $1;

-- name: DeleteOfflineTokenRev :execrows
DELETE FROM person_offline_tokens WHERE person = $1 AND rev = $2;

-- name: DeleteOfflineTokenGen :execrows
DELETE FROM person_offline_tokens WHERE person = $1 AND gen = $2;

-- Returns the row it deleted, so a revoke moves exactly that row (Q101).
-- name: TakeOfflineToken :one
DELETE FROM person_offline_tokens WHERE person = $1 RETURNING *;

-- name: ListOfflineTokens :many
SELECT * FROM person_offline_tokens ORDER BY person;

-- name: ExpiredOfflineTokens :many
SELECT * FROM person_offline_tokens WHERE updated_at < $1 ORDER BY person;

-- name: InsertOfflineRevocation :exec
INSERT INTO person_offline_revocations (id, gen, person, sealed, requested_at) VALUES ($1, $2, $3, $4, $5);

-- Every waiting row, for the janitor and Purge: the oldest request first.
-- name: ListOfflineRevocations :many
SELECT * FROM person_offline_revocations ORDER BY requested_at, id;

-- The waiting row with that id; person too, as the caller holds that person's lock.
-- name: DeleteOfflineRevocation :execrows
DELETE FROM person_offline_revocations WHERE id = $1 AND person = $2;

-- A second block keeps the first one's admin and time.
-- name: InsertAgentBlock :exec
INSERT INTO person_agent_blocks (person, blocked_by, blocked_at) VALUES ($1, $2, $3)
ON CONFLICT (person) DO NOTHING;

-- name: DeleteAgentBlock :execrows
DELETE FROM person_agent_blocks WHERE person = $1;

-- name: AgentBlocked :one
SELECT COUNT(*) FROM person_agent_blocks WHERE person = $1;
