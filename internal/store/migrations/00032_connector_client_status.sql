-- +goose Up
-- What the vendor's token endpoint last said of a connector's OAuth client
-- id and secret: 'verified' (checked when an admin saved them), 'unverified'
-- (the check could not be done), 'rejected' (a sign-in was refused with
-- invalid_client), or '' when nothing was asked. Saving another client id or
-- secret replaces it.
ALTER TABLE connectors ADD COLUMN oauth_client_status TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE connectors DROP COLUMN oauth_client_status;
