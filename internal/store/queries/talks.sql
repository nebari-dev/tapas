-- Every query that reads or writes a talk takes the person asking and
-- matches only the talk's starter or invitee.

-- name: InsertTalk :exec
INSERT INTO talks (id, topic, starter, invitee, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetTalk :one
SELECT * FROM talks WHERE id = sqlc.arg(id) AND (starter = sqlc.arg(person) OR invitee = sqlc.arg(person));

-- name: ListTalks :many
SELECT * FROM talks WHERE starter = sqlc.arg(person) OR invitee = sqlc.arg(person) ORDER BY updated_at DESC, id DESC;

-- name: TouchTalk :execrows
UPDATE talks SET updated_at = sqlc.arg(updated_at) WHERE id = sqlc.arg(id) AND (starter = sqlc.arg(person) OR invitee = sqlc.arg(person));

-- name: NextTalkSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) + 1 AS BIGINT) AS next FROM talk_messages WHERE talk_id = $1;

-- name: InsertTalkMessage :exec
INSERT INTO talk_messages (talk_id, seq, author, body, created_at) VALUES ($1, $2, $3, $4, $5);

-- name: ListTalkMessages :many
SELECT talk_messages.* FROM talk_messages JOIN talks ON talks.id = talk_messages.talk_id
WHERE talk_messages.talk_id = sqlc.arg(talk_id) AND (talks.starter = sqlc.arg(person) OR talks.invitee = sqlc.arg(person))
ORDER BY talk_messages.seq;
