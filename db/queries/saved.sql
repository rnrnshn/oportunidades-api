-- name: IsPublishedOpportunity :one
SELECT EXISTS (
  SELECT 1
  FROM opportunities
  WHERE id = $1
    AND deleted_at IS NULL
    AND is_active
    AND verified
);

-- name: SaveOpportunity :exec
INSERT INTO saved_opportunities (user_id, opportunity_id)
VALUES ($1, $2)
ON CONFLICT (user_id, opportunity_id) DO NOTHING;

-- name: UnsaveOpportunity :exec
DELETE FROM saved_opportunities
WHERE user_id = $1
  AND opportunity_id = $2;

-- name: ListSavedOpportunities :many
SELECT sqlc.embed(o)
FROM saved_opportunities s
JOIN opportunities o ON o.id = s.opportunity_id
WHERE s.user_id = $1
  AND o.deleted_at IS NULL
  AND o.is_active
  AND o.verified
ORDER BY s.created_at DESC
LIMIT $2 OFFSET $3;

-- name: CountSavedOpportunities :one
SELECT COUNT(*)
FROM saved_opportunities s
JOIN opportunities o ON o.id = s.opportunity_id
WHERE s.user_id = $1
  AND o.deleted_at IS NULL
  AND o.is_active
  AND o.verified;

-- name: ListSavedOpportunityIDs :many
SELECT s.opportunity_id
FROM saved_opportunities s
JOIN opportunities o ON o.id = s.opportunity_id
WHERE s.user_id = $1
  AND o.deleted_at IS NULL
  AND o.is_active
  AND o.verified;

-- name: IsActiveExternalVacancy :one
SELECT EXISTS (
  SELECT 1
  FROM external_vacancies
  WHERE id = $1
    AND status = 'active'
);

-- name: SaveExternalVacancy :exec
INSERT INTO saved_external_vacancies (user_id, external_vacancy_id)
VALUES ($1, $2)
ON CONFLICT (user_id, external_vacancy_id) DO NOTHING;

-- name: UnsaveExternalVacancy :exec
DELETE FROM saved_external_vacancies
WHERE user_id = $1
  AND external_vacancy_id = $2;

-- name: ListSavedExternalVacancyIDs :many
SELECT s.external_vacancy_id
FROM saved_external_vacancies s
JOIN external_vacancies v ON v.id = s.external_vacancy_id
WHERE s.user_id = $1
  AND v.status <> 'hidden';

-- ListSavedItems returns saved catalogue opportunities and saved external vacancies, newest first.
-- Saved external vacancies stay listed after they expire; hidden ones are left out.
-- name: ListSavedItems :many
SELECT items.kind, items.id, items.slug, items.title, items.type, items.organization, items.deadline,
  items.country, items.location, items.url, items.status, items.saved_at
FROM (
  SELECT 'opportunity'::text AS kind, o.id, o.slug::text AS slug, o.title, o.type, o.entity_name AS organization, o.deadline,
    o.country, COALESCE(o.location, '')::text AS location, ''::text AS url, 'active'::text AS status, s.created_at AS saved_at
  FROM saved_opportunities s
  JOIN opportunities o ON o.id = s.opportunity_id
  WHERE s.user_id = sqlc.arg(user_id)
    AND o.deleted_at IS NULL
    AND o.is_active
    AND o.verified
  UNION ALL
  SELECT 'external'::text, v.id, ''::text, v.title, 'emprego'::text, COALESCE(v.company, '')::text, v.deadline,
    COALESCE((SELECT cn.name FROM country_names cn WHERE cn.code = v.country_code ORDER BY cn.name LIMIT 1), '')::text,
    COALESCE(v.location, '')::text, v.url, v.status, s.created_at
  FROM saved_external_vacancies s
  JOIN external_vacancies v ON v.id = s.external_vacancy_id
  WHERE s.user_id = sqlc.arg(user_id)
    AND v.status <> 'hidden'
) AS items
ORDER BY items.saved_at DESC
LIMIT sqlc.arg(row_limit) OFFSET sqlc.arg(row_offset);

-- name: CountSavedItems :one
SELECT (
  (SELECT COUNT(*) FROM saved_opportunities s JOIN opportunities o ON o.id = s.opportunity_id
     WHERE s.user_id = $1 AND o.deleted_at IS NULL AND o.is_active AND o.verified)
  + (SELECT COUNT(*) FROM saved_external_vacancies s JOIN external_vacancies v ON v.id = s.external_vacancy_id
     WHERE s.user_id = $1 AND v.status <> 'hidden')
)::bigint;
