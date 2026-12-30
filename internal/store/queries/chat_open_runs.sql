-- One that ended with nothing private asked for in it is open again: what is
-- answered next goes on from what the channel read.
-- name: OpenChatRun :execrows
INSERT INTO chat_open_runs (conversation, app, opened_at) VALUES ($1, $2, $3)
ON CONFLICT (conversation) DO UPDATE SET app = excluded.app, opened_at = excluded.opened_at, ended_at = NULL
WHERE chat_open_runs.private_at IS NULL AND chat_open_runs.ended_at IS NOT NULL;

-- name: GetChatOpenRun :one
SELECT * FROM chat_open_runs WHERE conversation = $1;

-- The mark is one way, and needs says what was asked for first. A run that
-- ended takes it too: it would else be open again with what was read since.
-- name: MarkAppRunsPrivate :execrows
UPDATE chat_open_runs SET private_at = $1, needs = CASE WHEN ended_at IS NULL THEN $2 ELSE $3 END
WHERE app = $4 AND private_at IS NULL;

-- name: MarkRunPrivate :execrows
UPDATE chat_open_runs SET private_at = $1, needs = $2 WHERE conversation = $3 AND private_at IS NULL;

-- Those not private, and those of them that are answered now.
-- name: CountAppOpenRuns :one
SELECT COUNT(*) AS kept, COUNT(CASE WHEN ended_at IS NULL AND opened_at > $1 THEN 1 END) AS live
FROM chat_open_runs WHERE app = $2 AND private_at IS NULL;

-- name: EndChatOpenRun :execrows
UPDATE chat_open_runs SET ended_at = $1 WHERE conversation = $2 AND ended_at IS NULL;

-- name: MoveChatOpenRun :execrows
UPDATE chat_open_runs SET channel = $1, thread = $2 WHERE conversation = $3;

-- name: ChatOpenRunAt :one
SELECT conversation FROM chat_open_runs WHERE channel = $1 AND thread = $2 AND thread <> '' LIMIT 1;

-- name: AddChatBridgeKey :execrows
INSERT INTO chat_bridge_keys (app, bridge_key) VALUES ($1, $2) ON CONFLICT (app) DO NOTHING;

-- name: ChatBridgeKey :one
SELECT bridge_key FROM chat_bridge_keys WHERE app = $1;
