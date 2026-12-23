-- +goose Up
-- The files a create-app plan writes once approved, kept apart from the
-- plan's body so listing plans never reads them (internal/gateway/apps).
-- plan_id is plans.id; digest is the plan's filesDigest; files is a JSON
-- object {"files": {path: text}, "filesBase64": {path: base64}}. Rows go
-- with their plan when decided plans are swept.
CREATE TABLE plan_files (
    plan_id TEXT PRIMARY KEY,
    digest  TEXT NOT NULL,
    files   TEXT NOT NULL
);

-- +goose Down
DROP TABLE plan_files;
