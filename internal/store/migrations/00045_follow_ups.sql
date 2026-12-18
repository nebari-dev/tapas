-- +goose Up
-- follow_ups: work a meeting left someone to do, kept on one person's list
-- (person, their identity name). owner is who does it, as the meeting named
-- them (a name or an address), not necessarily a Tapas user. due is a date,
-- YYYY-MM-DD. added_by is the credential that added it, as JSON (a token's
-- name, an app's short name, or a job; {} for the person's own session), so
-- the person can tell what an agent added. Not audited; the user-remove path deletes a person's rows.
CREATE TABLE follow_ups (
    id         TEXT PRIMARY KEY,
    person     TEXT NOT NULL,
    title      TEXT NOT NULL,
    owner      TEXT NOT NULL,
    due        TEXT NOT NULL,
    meeting    TEXT NOT NULL,
    meeting_id TEXT NOT NULL,
    added_by   TEXT NOT NULL,
    state      TEXT NOT NULL,        -- open or done
    created_at BIGINT NOT NULL,
    done_at    BIGINT
);
CREATE INDEX follow_ups_person ON follow_ups (person, state, due);

-- +goose Down
DROP INDEX follow_ups_person;
DROP TABLE follow_ups;
