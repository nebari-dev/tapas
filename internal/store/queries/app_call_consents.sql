-- name: PutAppCallConsent :exec
INSERT INTO app_call_consents (person, app_id, app_name, app_owner, plan, agreed_at) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (person, app_id) DO UPDATE SET app_name = excluded.app_name, app_owner = excluded.app_owner, plan = excluded.plan, agreed_at = excluded.agreed_at;

-- name: GetAppCallConsent :one
SELECT * FROM app_call_consents WHERE person = $1 AND app_id = $2;

-- name: ListAppCallConsents :many
SELECT * FROM app_call_consents WHERE person = $1 ORDER BY agreed_at DESC, app_id;

-- name: DeleteAppCallConsent :execrows
DELETE FROM app_call_consents WHERE person = $1 AND app_id = $2;

-- name: DeleteAppCallConsentsFor :execrows
DELETE FROM app_call_consents WHERE person = $1;
