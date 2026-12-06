-- CountDueStudents counts eligible students still queued for matching (plan_digests waits for zero).
-- name: CountDueStudents :one
SELECT COUNT(*)
FROM student_profiles sp
JOIN users u ON u.id = sp.user_id
WHERE sp.match_due_at <= NOW()
  AND sp.consent_at IS NOT NULL
  AND sp.matching_enabled
  AND u.deleted_at IS NULL
  AND u.suspended_at IS NULL;

-- ListDigestRecipients returns students who want the digest, have no digest row for the date,
-- and have at least one match that fits Matching rule 9.
-- name: ListDigestRecipients :many
SELECT sp.user_id, u.name
FROM student_profiles sp
JOIN users u ON u.id = sp.user_id
WHERE sp.notify_email
  AND sp.consent_at IS NOT NULL
  AND sp.matching_enabled
  AND u.deleted_at IS NULL
  AND u.suspended_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM digest_deliveries d WHERE d.user_id = sp.user_id AND d.digest_date = sqlc.arg(digest_date)::date)
  AND EXISTS (
    SELECT 1 FROM matches m
    WHERE m.user_id = sp.user_id
      AND m.digest_date IS NULL
      AND m.status = 'new'
      AND m.score >= sqlc.arg(min_score)::int
      AND m.computed_at >= sp.notify_email_enabled_at
  );

-- ListDigestMatches returns the matches for one student's digest (Matching rule 9), best first.
-- name: ListDigestMatches :many
SELECT m.id, m.reason, o.slug AS opportunity_slug, v.url AS external_url,
  COALESCE(o.title, v.title)::text AS title,
  COALESCE(o.entity_name, v.company, '')::text AS organization,
  COALESCE(o.location, v.location, '')::text AS location
FROM matches m
JOIN student_profiles sp ON sp.user_id = m.user_id
LEFT JOIN opportunities o ON o.id = m.opportunity_id AND o.deleted_at IS NULL AND o.is_active AND o.verified
LEFT JOIN external_vacancies v ON v.id = m.external_vacancy_id AND v.status = 'active'
WHERE m.user_id = sqlc.arg(user_id)
  AND m.digest_date IS NULL
  AND m.status = 'new'
  AND m.score >= sqlc.arg(min_score)::int
  AND m.computed_at >= sp.notify_email_enabled_at
  AND (o.id IS NOT NULL OR v.id IS NOT NULL)
  AND COALESCE(o.deadline, v.deadline, 'infinity'::timestamptz) > NOW()
ORDER BY m.score DESC, m.computed_at DESC
LIMIT 10;

-- name: InsertDigestDelivery :execrows
INSERT INTO digest_deliveries (user_id, digest_date, match_ids, subject, html, text, idempotency_key)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (user_id, digest_date) DO NOTHING;

-- name: SetMatchesDigestDate :exec
UPDATE matches
SET digest_date = sqlc.arg(digest_date)::date
WHERE id = ANY(sqlc.arg(match_ids)::uuid[]);

-- ExpireStaleDigests stops retries 20 h after the first attempt (inside Resend's 24 h key window)
-- and frees the matches for a later digest.
-- name: ExpireStaleDigests :execrows
WITH stale AS (
  UPDATE digest_deliveries
  SET status = 'uncertain', last_error = COALESCE(last_error, 'no confirmation within 20 hours')
  WHERE status IN ('pending', 'failed')
    AND first_attempt_at < NOW() - INTERVAL '20 hours'
  RETURNING match_ids
)
UPDATE matches
SET digest_date = NULL
WHERE id IN (SELECT unnest(match_ids) FROM stale);

-- ClaimSendableDigest locks one digest that may be sent now, with what the send-time check needs.
-- name: ClaimSendableDigest :one
SELECT d.user_id, d.digest_date, d.match_ids, d.subject, d.html, d.text, d.idempotency_key, d.attempts,
  u.email, u.deleted_at, u.suspended_at,
  COALESCE(sp.notify_email, FALSE)::boolean AS notify_email,
  (sp.consent_at IS NOT NULL)::boolean AS has_consent
FROM digest_deliveries d
JOIN users u ON u.id = d.user_id
LEFT JOIN student_profiles sp ON sp.user_id = d.user_id
WHERE d.status IN ('pending', 'failed')
  AND d.attempts < 5
  -- A failed row waits 10 minutes, so one pass never spends all attempts at once.
  AND (d.status = 'pending' OR d.updated_at < NOW() - INTERVAL '10 minutes')
ORDER BY d.created_at
LIMIT 1
FOR UPDATE OF d SKIP LOCKED;

-- name: MarkDigestSent :exec
UPDATE digest_deliveries
SET status = 'sent',
    resend_id = $3,
    attempts = attempts + 1,
    first_attempt_at = COALESCE(first_attempt_at, NOW()),
    last_error = NULL
WHERE user_id = $1
  AND digest_date = $2;

-- name: MarkDigestRetry :exec
UPDATE digest_deliveries
SET status = 'failed',
    attempts = attempts + 1,
    first_attempt_at = COALESCE(first_attempt_at, NOW()),
    last_error = $3
WHERE user_id = $1
  AND digest_date = $2;

-- MarkDigestFinal ends a digest without a send (cancelled) or after an error that must not be retried (failed),
-- and frees its matches for a later digest.
-- name: MarkDigestFinal :exec
WITH ended AS (
  UPDATE digest_deliveries
  SET status = sqlc.arg(status)::text,
      attempts = CASE WHEN sqlc.arg(status)::text = 'failed' THEN 99 ELSE attempts END,
      first_attempt_at = COALESCE(first_attempt_at, NOW()),
      last_error = sqlc.narg(error)::text
  WHERE digest_deliveries.user_id = sqlc.arg(user_id)
    AND digest_deliveries.digest_date = sqlc.arg(digest_date)::date
  RETURNING match_ids
)
UPDATE matches
SET digest_date = NULL
WHERE id IN (SELECT unnest(match_ids) FROM ended);

-- Cleanup (loop D): student-matching data of soft-deleted users, and old digest and run rows.
-- name: PurgeDeletedUsersMatchingData :execrows
WITH deleted_users AS (
  SELECT id FROM users WHERE deleted_at IS NOT NULL
), m AS (
  DELETE FROM matches WHERE user_id IN (SELECT id FROM deleted_users)
), n AS (
  DELETE FROM notifications WHERE user_id IN (SELECT id FROM deleted_users)
), d AS (
  DELETE FROM digest_deliveries WHERE user_id IN (SELECT id FROM deleted_users)
), s AS (
  DELETE FROM saved_external_vacancies WHERE user_id IN (SELECT id FROM deleted_users)
), c AS (
  DELETE FROM company_matches WHERE user_id IN (SELECT id FROM deleted_users)
), e AS (
  DELETE FROM events WHERE user_id IN (SELECT id FROM deleted_users)
)
DELETE FROM student_profiles WHERE user_id IN (SELECT id FROM deleted_users);

-- name: DeleteOldDigestDeliveries :execrows
DELETE FROM digest_deliveries
WHERE created_at < NOW() - INTERVAL '90 days';

-- name: DeleteOldWorkerRuns :execrows
DELETE FROM worker_runs
WHERE run_date < CURRENT_DATE - 90;

-- name: ListNotifications :many
SELECT id, kind, title, body, link, read_at, created_at, updated_at
FROM notifications
WHERE user_id = $1
ORDER BY updated_at DESC
LIMIT 20;

-- name: CountUnreadNotifications :one
SELECT COUNT(*)
FROM notifications
WHERE user_id = $1
  AND read_at IS NULL;

-- name: MarkNotificationRead :execrows
UPDATE notifications
SET read_at = COALESCE(read_at, NOW())
WHERE id = $1
  AND user_id = $2;

-- name: MarkAllNotificationsRead :exec
UPDATE notifications
SET read_at = NOW()
WHERE user_id = $1
  AND read_at IS NULL;

-- UnsubscribeFromDigest turns the digest off for a student (one-click unsubscribe).
-- name: UnsubscribeFromDigest :execrows
UPDATE student_profiles
SET notify_email = FALSE
WHERE user_id = $1;
