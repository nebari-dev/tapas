-- +goose Up
-- A person's yes to the calls an app makes as them (#551): for the app, by
-- its row id, and the plan its owner approved its calls in, which the
-- person read when they agreed. A new approval is another plan, so it asks
-- again. The app's name and owner are as the person read them, to name it
-- once they can no longer open it or it is gone.
CREATE TABLE app_call_consents (
    person    TEXT NOT NULL,
    app_id    TEXT NOT NULL,
    app_name  TEXT NOT NULL,
    app_owner TEXT NOT NULL,
    plan      TEXT NOT NULL,
    agreed_at BIGINT NOT NULL, -- Unix milliseconds
    PRIMARY KEY (person, app_id)
);

-- The app that asked for a plan as the person using it, by its row id, which
-- what it has waiting for them is counted by; '' for every other plan, and
-- for one a version without this column stores.
ALTER TABLE plans ADD COLUMN app_id TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE plans DROP COLUMN app_id;
DROP TABLE app_call_consents;
