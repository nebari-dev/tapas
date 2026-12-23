-- name: InsertGapReport :exec
INSERT INTO gap_reports (id, reporter, kind, title, details, created_at, issue_repository) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: GetGapReport :one
SELECT * FROM gap_reports WHERE id = $1;

-- name: ListGapReportsByReporter :many
SELECT * FROM gap_reports WHERE reporter = $1 ORDER BY created_at DESC, id DESC;

-- name: ListGapReports :many
SELECT * FROM gap_reports ORDER BY created_at DESC, id DESC LIMIT $1;

-- name: CountGapReportsSince :one
SELECT count(*) FROM gap_reports WHERE reporter = $1 AND created_at >= $2;

-- name: DeleteStaleGapFiles :exec
DELETE FROM gap_report_files WHERE owner = $1 AND report_id IS NULL AND created_at < $2;

-- name: CountWaitingGapFiles :one
SELECT count(*) FROM gap_report_files WHERE owner = $1 AND report_id IS NULL;

-- name: InsertGapFile :exec
INSERT INTO gap_report_files (id, owner, name, content_type, data, created_at) VALUES ($1, $2, $3, $4, $5, $6);

-- name: TakeGapFile :execrows
UPDATE gap_report_files SET report_id = $1 WHERE id = $2 AND owner = $3 AND report_id IS NULL;

-- name: ListGapFiles :many
SELECT id, name, content_type, CAST(length(data) AS BIGINT) AS size, created_at FROM gap_report_files WHERE report_id = $1 ORDER BY created_at, id;

-- name: GetGapFile :one
SELECT * FROM gap_report_files WHERE report_id = $1 AND id = $2;

-- name: CountFreshWaitingGapFiles :one
SELECT count(*) FROM gap_report_files WHERE owner = $1 AND report_id IS NULL AND created_at >= $2;

-- name: InsertGapChat :exec
INSERT INTO gap_report_chats (id, report_id, conversation, title, messages, count, position, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: ListGapChats :many
SELECT id, conversation, title, count, created_at FROM gap_report_chats WHERE report_id = $1 ORDER BY position;

-- name: GetGapChat :one
SELECT * FROM gap_report_chats WHERE report_id = $1 AND id = $2;

-- name: ListGapReportsToFile :many
SELECT * FROM gap_reports
WHERE issue_repository = $1 AND issue_number = 0 AND created_at >= $2 AND (issue_tried_at IS NULL OR issue_tried_at < $3)
ORDER BY created_at, id LIMIT $4;

-- name: SetGapReportIssue :execrows
UPDATE gap_reports SET issue_number = $1, issue_url = $2, issue_error = '' WHERE id = $3 AND issue_number = 0;

-- name: SetGapReportIssueTrying :exec
UPDATE gap_reports SET issue_tried_at = $1 WHERE id = $2 AND issue_number = 0;

-- name: SetGapReportIssueError :exec
UPDATE gap_reports SET issue_error = $1, issue_tried_at = $2 WHERE id = $3;

-- name: ListGapReportsToAnnounce :many
SELECT * FROM gap_reports
WHERE slack_posted_at IS NULL AND created_at >= $1 AND (slack_tried_at IS NULL OR slack_tried_at < $2) AND issue_number >= $3
ORDER BY created_at, id LIMIT $4;

-- name: SetGapReportAnnounced :execrows
UPDATE gap_reports SET slack_posted_at = $1, slack_error = '' WHERE id = $2 AND slack_posted_at IS NULL;

-- name: SetGapReportAnnounceTrying :exec
UPDATE gap_reports SET slack_tried_at = $1 WHERE id = $2 AND slack_posted_at IS NULL;

-- name: SetGapReportAnnounceError :exec
UPDATE gap_reports SET slack_error = $1, slack_tried_at = $2 WHERE id = $3;

-- name: GetGapReportByIssue :one
SELECT * FROM gap_reports WHERE issue_repository = $1 AND issue_number = $2;

-- name: InsertGapUpdate :execrows
INSERT INTO gap_report_updates (id, report_id, source, kind, author, text, at) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (report_id, source) DO UPDATE SET text = excluded.text, seen_at = NULL WHERE gap_report_updates.text <> excluded.text;

-- name: SetGapReportIssueSeen :exec
UPDATE gap_reports SET issue_state = $1, issue_labels = $2 WHERE id = $3;

-- name: ListGapUpdates :many
SELECT * FROM gap_report_updates WHERE report_id = $1 ORDER BY at, id;

-- name: ListUnseenGapUpdates :many
SELECT r.id, r.title, count(*) AS updates FROM gap_report_updates u JOIN gap_reports r ON r.id = u.report_id
WHERE r.reporter = $1 AND u.seen_at IS NULL GROUP BY r.id, r.title ORDER BY r.id;

-- name: SetGapUpdatesSeen :exec
UPDATE gap_report_updates SET seen_at = $1 WHERE report_id = $2 AND seen_at IS NULL;

-- name: DeleteWaitingGapFiles :exec
DELETE FROM gap_report_files WHERE owner = $1 AND report_id IS NULL;

-- name: DeleteGapReportsByReporter :execrows
DELETE FROM gap_reports WHERE reporter = $1;

-- name: ListGapReportsClosedBefore :many
SELECT r.id, r.reporter FROM gap_reports r
WHERE r.issue_state = 'closed'
  AND EXISTS (SELECT 1 FROM gap_report_updates u WHERE u.report_id = r.id AND u.kind = 'closed')
  AND NOT EXISTS (SELECT 1 FROM gap_report_updates c WHERE c.report_id = r.id AND c.kind = 'closed' AND c.at >= $1)
ORDER BY r.id LIMIT $2;

-- name: DeleteClosedGapReport :execrows
DELETE FROM gap_reports WHERE id = $1 AND issue_state = 'closed';
