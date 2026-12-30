-- One that ended with nothing private asked for in it is open again: what is
-- answered next goes on from what the channel read.
-- name: OpenChatRun :execrows
INSERT INTO chat_open_runs (conversation, app, opened_at) VALUES ($1, $2, $3)
ON CONFLICT (conversation) DO UPDATE SET app = excluded.app, opened_at = excluded.opened_at, ended_at = NULL
WHERE chat_open_runs.private_at IS NULL AND chat_open_runs.ended_at IS NOT NULL;

-- name: GetChatOpenRun :one
SELECT * FROM chat_open_runs WHERE conversation = $1;

-- The mark is one way: only a run that is still open takes it, so needs
-- says what was asked for first.
-- name: MarkAppRunsPrivate :execrows
UPDATE chat_open_runs SET private_at = $1, needs = $2 WHERE app = $3 AND private_at IS NULL AND ended_at IS NULL;

-- name: MarkRunPrivate :execrows
UPDATE chat_open_runs SET private_at = $1, needs = $2 WHERE conversation = $3 AND private_at IS NULL;

-- name: CountAppOpenRuns :one
SELECT COUNT(*) FROM chat_open_runs WHERE app = $1 AND private_at IS NULL AND ended_at IS NULL AND opened_at > $2;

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
