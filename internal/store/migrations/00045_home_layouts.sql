-- +goose Up
-- A person's own arrangement of Home: its blocks, where each sits and how it
-- is set, as the JSON the web UI saved. A person with no row has the
-- standard arrangement. rev counts the person's saves, from 1.
CREATE TABLE home_layouts (
    owner      TEXT PRIMARY KEY,
    layout     TEXT NOT NULL,
    rev        BIGINT NOT NULL,
    updated_at BIGINT NOT NULL
);

-- +goose Down
DROP TABLE home_layouts;
