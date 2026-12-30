-- name: AddSlackFile :exec
INSERT INTO slack_files (conversation, file, person, channel, sharer, expires_at) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (conversation, file) DO NOTHING;

-- name: ListSlackFiles :many
SELECT * FROM slack_files WHERE conversation = $1 AND person = $2 AND expires_at >= $3 ORDER BY expires_at, file;

-- name: DeleteSlackFile :exec
DELETE FROM slack_files WHERE conversation = $1 AND file = $2 AND person = $3;

-- name: DeleteSlackFilesIn :exec
DELETE FROM slack_files WHERE conversation = $1 AND person = $2;

-- name: DeleteSlackFilesOf :exec
DELETE FROM slack_files WHERE person = $1;

-- name: SweepSlackFiles :exec
DELETE FROM slack_files WHERE expires_at < $1;
