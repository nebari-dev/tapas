-- +goose Up
-- The skills a person turned off for their chat's agent, each by its
-- folder's path in their home (.pi/agent/skills/<name>). A skill with no row
-- is on.
CREATE TABLE skill_off (
    owner      TEXT NOT NULL,
    path       TEXT NOT NULL,
    updated_at BIGINT NOT NULL,
    PRIMARY KEY (owner, path)
);

-- Each version of a skill's folder the person confirmed: kept as found
-- (keep), written by an approved change (add, change), removed (remove,
-- with the files it removed) or put back (restore). digest is the sha256
-- of the folder's files as Tapas reads them; files is a JSON object of each
-- file's path in the folder to its content in base64, and runnable a JSON
-- array of the paths of those its owner could run. A skill keeps its newest
-- versions only.
CREATE TABLE skill_versions (
    owner      TEXT NOT NULL,
    path       TEXT NOT NULL,
    version    BIGINT NOT NULL,
    kind       TEXT NOT NULL,
    digest     TEXT NOT NULL,
    files      TEXT NOT NULL,
    runnable   TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (owner, path, version)
);

-- +goose Down
DROP TABLE skill_versions;
DROP TABLE skill_off;
