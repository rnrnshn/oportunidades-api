-- name: InsertEvent :exec
INSERT INTO events (user_id, name, subject_type, subject_id)
VALUES (sqlc.arg(user_id), sqlc.arg(name)::text, sqlc.narg(subject_type)::text, sqlc.narg(subject_id));

-- MetricsPerDay counts events per Africa/Maputo day since `since`.
-- name: MetricsPerDay :many
SELECT (created_at AT TIME ZONE 'Africa/Maputo')::date AS day, name, COUNT(*)::int AS total
FROM events
WHERE created_at >= sqlc.arg(since)::timestamptz
GROUP BY 1, 2
ORDER BY 1, 2;

-- MetricsTotals counts events and distinct accounts per name since `since`.
-- name: MetricsTotals :many
SELECT name, COUNT(*)::int AS total, COUNT(DISTINCT user_id)::int AS accounts
FROM events
WHERE created_at >= sqlc.arg(since)::timestamptz
GROUP BY name
ORDER BY name;

-- MetricsTopVacancies ranks vacancies by opens and apply clicks since `since`.
-- name: MetricsTopVacancies :many
SELECT e.subject_type::text AS subject_type, e.subject_id,
  COALESCE(o.title, v.title, '')::text AS title,
  COALESCE(o.entity_name, v.company, '')::text AS organization,
  COUNT(*) FILTER (WHERE e.name = 'result_opened')::int AS opens,
  COUNT(*) FILTER (WHERE e.name = 'apply_clicked')::int AS apply_clicks,
  COUNT(*) FILTER (WHERE e.name = 'result_saved')::int AS saves
FROM events e
LEFT JOIN opportunities o ON e.subject_type = 'opportunity' AND o.id = e.subject_id
LEFT JOIN external_vacancies v ON e.subject_type = 'external' AND v.id = e.subject_id
WHERE e.created_at >= sqlc.arg(since)::timestamptz
  AND e.subject_type IN ('opportunity', 'external')
  AND e.name IN ('result_opened', 'apply_clicked', 'result_saved')
GROUP BY e.subject_type, e.subject_id, o.title, v.title, o.entity_name, v.company
ORDER BY apply_clicks DESC, opens DESC, saves DESC
LIMIT sqlc.arg(row_limit)::int;
