-- EnqueueEligibleStudents queues every eligible student who is not already queued (daily enqueue step).
-- name: EnqueueEligibleStudents :execrows
UPDATE student_profiles sp
SET match_due_at = NOW(),
    match_request_seq = sp.match_request_seq + 1,
    match_attempts = 0
FROM users u
WHERE u.id = sp.user_id
  AND u.deleted_at IS NULL
  AND u.suspended_at IS NULL
  AND sp.consent_at IS NOT NULL
  AND sp.matching_enabled
  AND sp.match_due_at IS NULL;

-- ClaimDueStudent leases the oldest due student. SKIP LOCKED keeps two workers off the same student.
-- name: ClaimDueStudent :one
WITH next AS (
  SELECT sp.user_id
  FROM student_profiles sp
  WHERE sp.match_due_at <= NOW()
    AND (sp.match_lease_until IS NULL OR sp.match_lease_until < NOW())
  ORDER BY sp.match_due_at
  LIMIT 1
  FOR UPDATE SKIP LOCKED
)
UPDATE student_profiles sp
SET match_lease_until = NOW() + INTERVAL '10 minutes'
FROM next, users u
WHERE sp.user_id = next.user_id
  AND u.id = sp.user_id
RETURNING sp.user_id, sp.location, sp.country_code, sp.open_to_remote, sp.degree_level, sp.institution, sp.course,
  sp.graduation_year, sp.areas, sp.skills, sp.languages, sp.experience, sp.summary,
  sp.consent_at, sp.consent_version, sp.matching_enabled, sp.profile_version, sp.match_request_seq, sp.match_attempts,
  sp.match_batch_date, sp.match_batches, u.deleted_at, u.suspended_at;

-- name: LockStudentForWrite :one
SELECT sp.consent_at, sp.matching_enabled, sp.profile_version, sp.match_request_seq, u.deleted_at, u.suspended_at
FROM student_profiles sp
JOIN users u ON u.id = sp.user_id
WHERE sp.user_id = $1
FOR UPDATE OF sp;

-- CompleteStudentMatch records a finished batch. match_due_at changes only if no newer request arrived (compare-and-set).
-- name: CompleteStudentMatch :exec
UPDATE student_profiles
SET match_lease_until = NULL,
    match_attempts = 0,
    match_last_error = NULL,
    last_matched_at = NOW(),
    match_batch_date = sqlc.arg(batch_date)::date,
    match_batches = CASE WHEN match_batch_date = sqlc.arg(batch_date)::date THEN match_batches + 1 ELSE 1 END,
    match_due_at = CASE WHEN match_request_seq = sqlc.arg(claimed_seq)::bigint THEN sqlc.narg(next_due)::timestamptz ELSE match_due_at END
WHERE user_id = sqlc.arg(user_id);

-- name: FailStudentMatch :exec
UPDATE student_profiles
SET match_lease_until = NULL,
    match_attempts = match_attempts + 1,
    match_last_error = sqlc.arg(error)::text,
    match_due_at = CASE WHEN match_request_seq = sqlc.arg(claimed_seq)::bigint THEN sqlc.narg(next_due)::timestamptz ELSE match_due_at END
WHERE user_id = sqlc.arg(user_id);

-- ReleaseStudent drops the lease without results. clear_due also clears match_due_at when no newer request arrived.
-- name: ReleaseStudent :exec
UPDATE student_profiles
SET match_lease_until = NULL,
    match_due_at = CASE WHEN sqlc.arg(clear_due)::boolean AND match_request_seq = sqlc.arg(claimed_seq)::bigint THEN NULL ELSE match_due_at END
WHERE user_id = sqlc.arg(user_id);

-- ListCatalogueCandidates returns open catalogue jobs in the student's country (or remote), with any existing match state.
-- name: ListCatalogueCandidates :many
SELECT o.id, o.title, o.entity_name, o.description, o.requirements, o.area, o.location, o.is_remote, o.deadline, o.created_at,
  cn.code AS country_code, m.status AS match_status, m.item_hash AS match_item_hash, m.profile_version AS match_profile_version
FROM opportunities o
LEFT JOIN country_names cn ON cn.name = o.country
LEFT JOIN matches m ON m.user_id = sqlc.arg(user_id) AND m.opportunity_id = o.id
WHERE o.type = 'emprego'
  AND o.deleted_at IS NULL
  AND o.is_active
  AND o.verified
  AND (o.deadline IS NULL OR o.deadline > NOW())
  AND (cn.code = sqlc.arg(country_code)::text OR (o.is_remote AND sqlc.arg(open_to_remote)::boolean))
  AND (m.id IS NULL OR m.status <> 'dismissed')
ORDER BY o.created_at DESC
LIMIT 1000;

-- name: ListExternalCandidates :many
SELECT v.id, v.title, v.company, v.description, v.area, v.location, v.is_remote, v.deadline, v.first_seen_at, v.country_code, v.content_hash,
  m.status AS match_status, m.item_hash AS match_item_hash, m.profile_version AS match_profile_version
FROM external_vacancies v
LEFT JOIN matches m ON m.user_id = sqlc.arg(user_id) AND m.external_vacancy_id = v.id
WHERE v.status = 'active'
  AND (v.deadline IS NULL OR v.deadline > NOW())
  AND (v.country_code = sqlc.arg(country_code)::text OR (v.is_remote AND sqlc.arg(open_to_remote)::boolean))
  AND (m.id IS NULL OR m.status <> 'dismissed')
ORDER BY v.first_seen_at DESC
LIMIT 1000;

-- Upserts never touch a dismissed match.
-- name: UpsertOpportunityMatch :exec
INSERT INTO matches (user_id, opportunity_id, score, reason, item_hash, profile_version)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id, opportunity_id) WHERE opportunity_id IS NOT NULL DO UPDATE SET
  score = EXCLUDED.score,
  reason = EXCLUDED.reason,
  item_hash = EXCLUDED.item_hash,
  profile_version = EXCLUDED.profile_version,
  computed_at = NOW()
WHERE matches.status <> 'dismissed';

-- name: UpsertExternalMatch :exec
INSERT INTO matches (user_id, external_vacancy_id, score, reason, item_hash, profile_version)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id, external_vacancy_id) WHERE external_vacancy_id IS NOT NULL DO UPDATE SET
  score = EXCLUDED.score,
  reason = EXCLUDED.reason,
  item_hash = EXCLUDED.item_hash,
  profile_version = EXCLUDED.profile_version,
  computed_at = NOW()
WHERE matches.status <> 'dismissed';

-- MarkInAppNotified flags new visible matches for the in-app notice and returns how many were flagged.
-- name: MarkInAppNotified :one
WITH marked AS (
  UPDATE matches
  SET in_app_notified_at = NOW()
  WHERE user_id = sqlc.arg(user_id)
    AND in_app_notified_at IS NULL
    AND status = 'new'
    AND score >= sqlc.arg(min_score)::int
  RETURNING 1
)
SELECT COUNT(*) FROM marked;

-- name: CountInAppNotifiedSince :one
SELECT COUNT(*)
FROM matches
WHERE user_id = $1
  AND in_app_notified_at >= $2;

-- name: UpsertMatchNotification :exec
INSERT INTO notifications (user_id, kind, title, body, link, dedupe_key)
VALUES ($1, 'matches', $2, $3, '/recomendacoes', $4)
ON CONFLICT (user_id, dedupe_key) DO UPDATE SET
  title = EXCLUDED.title,
  body = EXCLUDED.body,
  read_at = NULL;

-- ListUserMatches returns visible matches (score at or above the threshold) whose item is still open.
-- name: ListUserMatches :many
SELECT m.id, m.score, m.reason, m.status, m.computed_at,
  m.opportunity_id, o.slug AS opportunity_slug, o.type AS opportunity_type,
  m.external_vacancy_id, v.url AS external_url, v.source_key,
  COALESCE(o.title, v.title)::text AS title,
  COALESCE(o.entity_name, v.company, '')::text AS organization,
  COALESCE(o.location, v.location, '')::text AS location,
  COALESCE(o.is_remote, v.is_remote)::boolean AS is_remote,
  COALESCE(o.deadline, v.deadline) AS deadline
FROM matches m
LEFT JOIN opportunities o ON o.id = m.opportunity_id AND o.deleted_at IS NULL AND o.is_active AND o.verified
LEFT JOIN external_vacancies v ON v.id = m.external_vacancy_id AND v.status = 'active'
WHERE m.user_id = sqlc.arg(user_id)
  AND m.score >= sqlc.arg(min_score)::int
  AND m.status = ANY(sqlc.arg(statuses)::text[])
  AND (o.id IS NOT NULL OR v.id IS NOT NULL)
  AND COALESCE(o.deadline, v.deadline, 'infinity'::timestamptz) > NOW()
ORDER BY m.score DESC, m.computed_at DESC
LIMIT sqlc.arg(row_limit) OFFSET sqlc.arg(row_offset);

-- name: CountUserMatches :one
SELECT COUNT(*)
FROM matches m
LEFT JOIN opportunities o ON o.id = m.opportunity_id AND o.deleted_at IS NULL AND o.is_active AND o.verified
LEFT JOIN external_vacancies v ON v.id = m.external_vacancy_id AND v.status = 'active'
WHERE m.user_id = sqlc.arg(user_id)
  AND m.score >= sqlc.arg(min_score)::int
  AND m.status = ANY(sqlc.arg(statuses)::text[])
  AND (o.id IS NOT NULL OR v.id IS NOT NULL)
  AND COALESCE(o.deadline, v.deadline, 'infinity'::timestamptz) > NOW();

-- name: UpdateMatchStatus :one
UPDATE matches
SET status = $3
WHERE id = $1
  AND user_id = $2
RETURNING id, status;

-- RequestMatchRefresh queues an eligible student now.
-- name: RequestMatchRefresh :execrows
UPDATE student_profiles
SET match_due_at = NOW(),
    match_request_seq = match_request_seq + 1
WHERE user_id = $1
  AND consent_at IS NOT NULL
  AND matching_enabled;

-- ClaimStudent leases one student for a search they asked for on the site. No rows means
-- there is no profile or a search for this student is already running.
-- name: ClaimStudent :one
UPDATE student_profiles sp
SET match_lease_until = NOW() + INTERVAL '3 minutes'
FROM users u
WHERE sp.user_id = sqlc.arg(user_id)
  AND u.id = sp.user_id
  AND (sp.match_lease_until IS NULL OR sp.match_lease_until < NOW())
RETURNING sp.user_id, sp.location, sp.country_code, sp.open_to_remote, sp.degree_level, sp.institution, sp.course,
  sp.graduation_year, sp.areas, sp.skills, sp.languages, sp.experience, sp.summary,
  sp.consent_at, sp.consent_version, sp.matching_enabled, sp.profile_version, sp.match_request_seq, sp.match_attempts,
  sp.match_batch_date, sp.match_batches, sp.match_due_at, sp.last_matched_at, u.deleted_at, u.suspended_at;

-- ReserveSearch takes one of the day's searches before any model call. No row means the quota is used.
-- name: ReserveSearch :one
UPDATE student_profiles
SET searches_used = CASE WHEN search_date = sqlc.arg(today)::date THEN searches_used + 1 ELSE 1 END,
    search_date = sqlc.arg(today)::date
WHERE user_id = sqlc.arg(user_id)
  AND (search_date IS DISTINCT FROM sqlc.arg(today)::date OR searches_used < sqlc.arg(daily_limit)::smallint)
RETURNING searches_used;

-- RefundSearch gives back a search that failed on our side, on the same day only.
-- name: RefundSearch :exec
UPDATE student_profiles
SET searches_used = searches_used - 1
WHERE user_id = sqlc.arg(user_id)
  AND search_date = sqlc.arg(today)::date
  AND searches_used > 0;
