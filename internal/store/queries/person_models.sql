-- name: UpsertPersonModels :exec
INSERT INTO person_models (person, models, fetched_at) VALUES ($1, $2, $3)
ON CONFLICT (person) DO UPDATE SET models = excluded.models, fetched_at = excluded.fetched_at;

-- name: GetPersonModels :one
SELECT * FROM person_models WHERE person = $1;

-- name: DeletePersonModels :exec
DELETE FROM person_models WHERE person = $1;
