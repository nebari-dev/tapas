-- +goose Up
-- Changes to an app's code that its owner or a collaborator proposed from a
-- branch of the app's repository: the gateway inserts a row (state
-- Requested), the controller opens the pull request with the app's repository
-- token and records it (Open, or Failed with the reason). author is who
-- proposed it, an identity name; namespace is where the preview of a
-- collaborator's change runs. The merge columns record who asked to merge
-- (merge_requested_by, at head merge_head) and who merged (merged_by): the
-- change's attribution in the app's history. merge_via is what let the
-- requester merge (owner, platform-admin or collaborator), checked again
-- before the merge is made.
CREATE TABLE app_changes (
    id TEXT PRIMARY KEY,
    app_id TEXT NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    author TEXT NOT NULL,
    branch TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    pull_number BIGINT NOT NULL DEFAULT 0,
    head_sha TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '',
    merge_requested_by TEXT NOT NULL DEFAULT '',
    merge_via TEXT NOT NULL DEFAULT '',
    merge_head TEXT NOT NULL DEFAULT '',
    merged_by TEXT NOT NULL DEFAULT '',
    merge_commit TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL
);
CREATE INDEX app_changes_app ON app_changes (app_id, created_at);
CREATE INDEX app_changes_state ON app_changes (state);

-- +goose Down
DROP TABLE app_changes;
