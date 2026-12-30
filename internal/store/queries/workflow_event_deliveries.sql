-- name: GetEventDelivery :one
SELECT * FROM workflow_event_deliveries WHERE job_id = $1 AND source = $2 AND event_id = $3;

-- name: CountEventDeliveriesSince :one
SELECT COUNT(*) FROM workflow_event_deliveries WHERE job_id = $1 AND created_at >= $2;

-- name: InsertEventDelivery :exec
INSERT INTO workflow_event_deliveries (job_id, source, event_id, run_id, created_at) VALUES ($1, $2, $3, $4, $5);

-- name: DeleteEventDeliveriesBefore :exec
DELETE FROM workflow_event_deliveries WHERE job_id = $1 AND created_at < $2;
