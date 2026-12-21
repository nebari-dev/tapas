-- name: InsertGapReport :exec
INSERT INTO gap_reports (id, reporter, kind, title, details, created_at) VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetGapReport :one
SELECT * FROM gap_reports WHERE id = $1;

-- name: ListGapReportsByReporter :many
SELECT * FROM gap_reports WHERE reporter = $1 ORDER BY created_at DESC, id DESC;

-- name: CountGapReportsSince :one
SELECT count(*) FROM gap_reports WHERE reporter = $1 AND created_at >= $2;

-- name: DeleteGapReportsByReporter :execrows
DELETE FROM gap_reports WHERE reporter = $1;
