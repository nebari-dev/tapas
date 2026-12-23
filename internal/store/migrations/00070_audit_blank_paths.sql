-- +goose Up
-- Up to Tapas 0.5.46 the audit row of a file read, saved, created or
-- uploaded had the file's or folder's path as its object name. Rows written
-- since have none; this takes it out of the older ones. Nothing else in a
-- row changes, its export state included, but for one thing: a chat upload
-- named its conversation only in that path, chat-uploads/<conversation ID>,
-- so the ID first goes where newer rows have it.
UPDATE audit_events SET object_id = substr(object_name, 14)
WHERE object_kind = 'file' AND action = 'file.upload' AND object_id = ''
  AND object_name LIKE 'chat-uploads/________-____-____-____-____________';
UPDATE audit_events SET object_name = '' WHERE object_kind = 'file' AND object_name <> '';

-- +goose Down
-- Nothing to do: the paths are gone and cannot be put back.
