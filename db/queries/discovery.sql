-- name: ListJobSources :many
SELECT *
FROM job_sources
ORDER BY key;

-- name: GetJobSource :one
SELECT *
FROM job_sources
WHERE key = $1;

-- RecordJobSourceTermsReview creates the row on first use; sources are defined in code.
-- name: RecordJobSourceTermsReview :one
INSERT INTO job_sources (key, name, base_url, allowed_hosts, terms_reviewed_at, terms_notes)
VALUES ($1, $2, $3, $4, NOW(), $5)
ON CONFLICT (key) DO UPDATE SET
  name = EXCLUDED.name,
  base_url = EXCLUDED.base_url,
  allowed_hosts = EXCLUDED.allowed_hosts,
  terms_reviewed_at = NOW(),
  terms_notes = EXCLUDED.terms_notes
RETURNING *;

-- name: SetJobSourceActive :one
UPDATE job_sources
SET active = sqlc.arg(active)::boolean
WHERE key = sqlc.arg(key)
  AND (NOT sqlc.arg(active)::boolean OR terms_reviewed_at IS NOT NULL)
RETURNING *;

-- name: RecordJobSourceSuccess :exec
UPDATE job_sources
SET last_success_at = NOW(),
    last_error = NULL,
    consecutive_failures = 0
WHERE key = $1;

-- name: RecordJobSourceFailure :exec
UPDATE job_sources
SET last_error = $2,
    consecutive_failures = consecutive_failures + 1
WHERE key = $1;

-- ListKnownVacancyURLs returns stored and skipped URLs with the time they were last read.
-- name: ListKnownVacancyURLs :many
SELECT url, updated_at AS checked_at
FROM external_vacancies
WHERE url = ANY(sqlc.arg(urls)::text[])
UNION ALL
SELECT url, skipped_at AS checked_at
FROM skipped_vacancy_urls
WHERE url = ANY(sqlc.arg(urls)::text[]);

-- name: RecordSkippedVacancyURL :exec
INSERT INTO skipped_vacancy_urls (url, source_key, reason)
VALUES ($1, $2, $3)
ON CONFLICT (url) DO UPDATE SET reason = EXCLUDED.reason, skipped_at = NOW();

-- name: PurgeSkippedVacancyURLs :execrows
DELETE FROM skipped_vacancy_urls
WHERE skipped_at < NOW() - INTERVAL '90 days';

-- name: TouchExternalVacancies :exec
UPDATE external_vacancies
SET last_seen_at = NOW()
WHERE source_key = $1
  AND url = ANY(sqlc.arg(urls)::text[]);

-- UpsertExternalVacancy keeps hidden and promoted rows as they are and reactivates expired rows seen again.
-- name: UpsertExternalVacancy :exec
INSERT INTO external_vacancies (
  source_key, url, title, company, location, country_code, is_remote, area, description, deadline, content_hash
) VALUES (
  $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11
)
ON CONFLICT (url) DO UPDATE SET
  title = EXCLUDED.title,
  company = EXCLUDED.company,
  location = EXCLUDED.location,
  country_code = EXCLUDED.country_code,
  is_remote = EXCLUDED.is_remote,
  area = EXCLUDED.area,
  description = EXCLUDED.description,
  deadline = EXCLUDED.deadline,
  content_hash = EXCLUDED.content_hash,
  last_seen_at = NOW(),
  status = CASE WHEN external_vacancies.status = 'expired' THEN 'active' ELSE external_vacancies.status END,
  expires_at = CASE WHEN external_vacancies.status = 'expired' THEN NULL ELSE external_vacancies.expires_at END,
  updated_at = CASE WHEN external_vacancies.content_hash = EXCLUDED.content_hash THEN external_vacancies.updated_at ELSE NOW() END;

-- ExpireExternalVacancies expires vacancies past their deadline or missing from their source for 3 days.
-- name: ExpireExternalVacancies :execrows
UPDATE external_vacancies
SET status = 'expired',
    expires_at = NOW()
WHERE status = 'active'
  AND (deadline < NOW() OR last_seen_at < NOW() - INTERVAL '3 days');

-- name: PurgeExternalVacancies :execrows
DELETE FROM external_vacancies v
WHERE v.status = 'expired'
  AND v.expires_at < NOW() - INTERVAL '90 days'
  AND NOT EXISTS (SELECT 1 FROM saved_external_vacancies s WHERE s.external_vacancy_id = v.id);

-- name: ListExternalVacancies :many
SELECT *
FROM external_vacancies
WHERE (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status))
  AND (sqlc.narg(q)::text IS NULL OR title ILIKE '%' || sqlc.narg(q) || '%' OR company ILIKE '%' || sqlc.narg(q) || '%')
ORDER BY first_seen_at DESC
LIMIT $1 OFFSET $2;

-- name: CountExternalVacancies :one
SELECT COUNT(*)
FROM external_vacancies
WHERE (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status))
  AND (sqlc.narg(q)::text IS NULL OR title ILIKE '%' || sqlc.narg(q) || '%' OR company ILIKE '%' || sqlc.narg(q) || '%');

-- name: GetExternalVacancy :one
SELECT *
FROM external_vacancies
WHERE id = $1;

-- name: HideExternalVacancy :one
UPDATE external_vacancies
SET status = 'hidden'
WHERE id = $1
  AND status IN ('active', 'expired')
RETURNING *;

-- name: MarkExternalVacancyPromoted :one
UPDATE external_vacancies
SET status = 'promoted',
    promoted_opportunity_id = $2
WHERE id = $1
RETURNING *;

-- name: GetCountryNameByCode :one
SELECT name
FROM country_names
WHERE code = $1
ORDER BY name
LIMIT 1;
