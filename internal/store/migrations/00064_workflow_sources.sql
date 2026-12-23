-- +goose Up
-- Workflows imported from outside: a Git repository's folder or an OCI
-- registry's bundle. source_kind is '' for a workflow published from a
-- home, 'git' or 'oci'; source_url is the repository (an https address, or
-- registry/repository for OCI) and source_path the folder in it. Every
-- version of a workflow comes from the same source. A version's
-- source_revision is the commit (40 hex) or the manifest digest it was
-- imported at; its repository and digest are still the bundle Tapas pushed
-- to the workflows registry, which installs pull.
ALTER TABLE workflows ADD COLUMN source_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE workflows ADD COLUMN source_url TEXT NOT NULL DEFAULT '';
ALTER TABLE workflows ADD COLUMN source_path TEXT NOT NULL DEFAULT '';
ALTER TABLE workflow_versions ADD COLUMN source_revision TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE workflow_versions DROP COLUMN source_revision;
ALTER TABLE workflows DROP COLUMN source_path;
ALTER TABLE workflows DROP COLUMN source_url;
ALTER TABLE workflows DROP COLUMN source_kind;
