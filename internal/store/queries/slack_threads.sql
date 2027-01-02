-- name: UseSlackThread :exec
INSERT INTO slack_threads (team, channel, thread, sender, used_at) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (team, channel, thread, sender) DO UPDATE SET used_at = excluded.used_at;

-- name: CountSlackThread :one
SELECT COUNT(*) FROM slack_threads WHERE team = $1 AND channel = $2 AND thread = $3 AND sender = $4 AND used_at >= $5;

-- name: TellSlackThread :execrows
UPDATE slack_threads SET told = $1 WHERE team = $2 AND channel = $3 AND thread = $4 AND sender = $5 AND (told = '' OR told = $1 OR told NOT LIKE sqlc.arg(same));

-- name: AnswerSlackThread :exec
UPDATE slack_threads SET told = '' WHERE team = $1 AND channel = $2 AND thread = $3 AND sender = $4 AND told <> '' AND told NOT LIKE sqlc.arg(keep);

-- name: SweepSlackThreads :execrows
DELETE FROM slack_threads WHERE used_at < $1;
