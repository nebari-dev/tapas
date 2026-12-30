-- +goose Up
-- A question asked in a Slack channel, while its answer is written where
-- everyone there reads it. app is the person's chat app that answers
-- (<namespace>/<name>). private_at is set, before the app is given it, once
-- it asks for anything private, and never cleared: from then on nothing of
-- the answer goes to the channel, and needs says what was asked for. channel
-- and thread are where in the person's direct messages it goes on, '' until
-- it does. ended_at is set once it was answered.
CREATE TABLE chat_open_runs (
    conversation TEXT PRIMARY KEY,
    app          TEXT NOT NULL,
    opened_at    BIGINT NOT NULL, -- Unix milliseconds
    private_at   BIGINT,
    needs        TEXT NOT NULL DEFAULT '',
    ended_at     BIGINT,
    channel      TEXT NOT NULL DEFAULT '',
    thread       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX chat_open_runs_app ON chat_open_runs (app) WHERE private_at IS NULL AND ended_at IS NULL;
CREATE INDEX chat_open_runs_thread ON chat_open_runs (channel, thread) WHERE thread <> '';

-- What the gateway tells an app's chat bridge it is the gateway by. A
-- command an open run starts in the app's pod reaches the bridge too, and
-- would else read the person's other conversations there.
CREATE TABLE chat_bridge_keys (
    app        TEXT PRIMARY KEY,
    bridge_key TEXT NOT NULL
);

-- +goose Down
DROP TABLE chat_bridge_keys;
DROP INDEX chat_open_runs_thread;
DROP INDEX chat_open_runs_app;
DROP TABLE chat_open_runs;
