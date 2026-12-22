-- +goose Up
-- The drafts of an app's repository (branches drafts/<author>/<name>), each
-- with the number its preview keeps. A removed draft's row stays, marked
-- gone, so its number is never given to another draft.
CREATE TABLE app_drafts (
    app_id TEXT NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    ref TEXT NOT NULL,
    author TEXT NOT NULL,
    number BIGINT NOT NULL,
    gone BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (app_id, ref),
    UNIQUE (app_id, number)
);

-- +goose Down
DROP TABLE app_drafts;
