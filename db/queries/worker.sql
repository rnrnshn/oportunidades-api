-- name: EnsureWorkerRun :exec
INSERT INTO worker_runs (step, run_date)
VALUES ($1, $2)
ON CONFLICT (step, run_date) DO NOTHING;

-- name: GetWorkerRunStatus :one
SELECT status
FROM worker_runs
WHERE step = $1
  AND run_date = $2;

-- ClaimWorkerRun takes the lease when it has expired. The new attempts value is the fencing token for renew and finish.
-- name: ClaimWorkerRun :one
UPDATE worker_runs
SET status = 'running',
    lease_until = NOW() + (sqlc.arg(lease_seconds)::int * INTERVAL '1 second'),
    attempts = attempts + 1,
    started_at = NOW(),
    finished_at = NULL,
    error = NULL
WHERE step = sqlc.arg(step)
  AND run_date = sqlc.arg(run_date)
  AND status <> 'done'
  AND lease_until <= NOW()
  AND attempts < sqlc.arg(max_attempts)::int
RETURNING attempts;

-- name: RenewWorkerRun :execrows
UPDATE worker_runs
SET lease_until = NOW() + (sqlc.arg(lease_seconds)::int * INTERVAL '1 second')
WHERE step = sqlc.arg(step)
  AND run_date = sqlc.arg(run_date)
  AND status = 'running'
  AND attempts = sqlc.arg(token)::int;

-- name: FinishWorkerRun :execrows
UPDATE worker_runs
SET status = sqlc.arg(status),
    lease_until = NOW(),
    finished_at = NOW(),
    error = sqlc.narg(error)
WHERE step = sqlc.arg(step)
  AND run_date = sqlc.arg(run_date)
  AND status = 'running'
  AND attempts = sqlc.arg(token)::int;
