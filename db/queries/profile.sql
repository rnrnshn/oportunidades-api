-- name: GetStudentProfile :one
SELECT *
FROM student_profiles
WHERE user_id = $1;

-- name: GetStudentProfileForUpdate :one
SELECT *
FROM student_profiles
WHERE user_id = $1
FOR UPDATE;

-- UpsertStudentProfile writes the editable fields, settings and queue state. It inserts the caller's locked consent
-- values only so the proposed row passes the CHECK constraints; on conflict, consent columns are left to the consent queries.
-- name: UpsertStudentProfile :one
INSERT INTO student_profiles (
  user_id, location, country_code, open_to_remote, degree_level, institution, course, graduation_year,
  areas, skills, languages, experience, summary,
  matching_enabled, notify_email, notify_email_enabled_at,
  profile_version, match_due_at, match_request_seq,
  consent_at, consent_version
) VALUES (
  $1, $2, $3, $4, $5, $6, $7, $8,
  $9, $10, $11, $12, $13,
  $14, $15, $16,
  $17, $18, $19,
  $20, $21
)
ON CONFLICT (user_id) DO UPDATE SET
  location = EXCLUDED.location,
  country_code = EXCLUDED.country_code,
  open_to_remote = EXCLUDED.open_to_remote,
  degree_level = EXCLUDED.degree_level,
  institution = EXCLUDED.institution,
  course = EXCLUDED.course,
  graduation_year = EXCLUDED.graduation_year,
  areas = EXCLUDED.areas,
  skills = EXCLUDED.skills,
  languages = EXCLUDED.languages,
  experience = EXCLUDED.experience,
  summary = EXCLUDED.summary,
  matching_enabled = EXCLUDED.matching_enabled,
  notify_email = EXCLUDED.notify_email,
  notify_email_enabled_at = EXCLUDED.notify_email_enabled_at,
  profile_version = EXCLUDED.profile_version,
  match_due_at = EXCLUDED.match_due_at,
  match_request_seq = EXCLUDED.match_request_seq
RETURNING *;

-- name: GiveConsent :one
INSERT INTO student_profiles (user_id, consent_at, consent_version)
VALUES ($1, NOW(), $2)
ON CONFLICT (user_id) DO UPDATE SET
  consent_at = NOW(),
  consent_version = EXCLUDED.consent_version
RETURNING *;

-- name: WithdrawConsent :one
UPDATE student_profiles
SET consent_at = NULL,
    consent_version = NULL,
    matching_enabled = FALSE,
    match_due_at = NULL,
    match_request_seq = match_request_seq + 1
WHERE user_id = $1
RETURNING *;

-- name: InsertConsentEvent :exec
INSERT INTO consent_events (user_id, action, consent_version, purpose)
VALUES ($1, $2, $3, sqlc.arg(purpose)::text);

-- name: GivePartnerConsent :one
INSERT INTO student_profiles (user_id, partner_consent_at, partner_consent_version)
VALUES ($1, NOW(), $2)
ON CONFLICT (user_id) DO UPDATE SET
  partner_consent_at = NOW(),
  partner_consent_version = EXCLUDED.partner_consent_version
RETURNING *;

-- name: WithdrawPartnerConsent :one
UPDATE student_profiles
SET partner_consent_at = NULL,
    partner_consent_version = NULL
WHERE user_id = $1
RETURNING *;

-- name: DeleteUserCompanyMatches :exec
DELETE FROM company_matches
WHERE user_id = $1;

-- CancelPendingDigests cancels unsent digests and frees their matches for a later digest.
-- name: CancelPendingDigests :exec
WITH cancelled AS (
  UPDATE digest_deliveries
  SET status = 'cancelled'
  WHERE digest_deliveries.user_id = $1
    AND status IN ('pending', 'failed')
  RETURNING match_ids
)
UPDATE matches
SET digest_date = NULL
WHERE matches.user_id = $1
  AND id IN (SELECT unnest(match_ids) FROM cancelled);

-- name: DeleteStudentProfile :exec
DELETE FROM student_profiles
WHERE user_id = $1;

-- name: DeleteUserMatches :exec
DELETE FROM matches
WHERE user_id = $1;

-- name: DeleteUserMatchNotifications :exec
DELETE FROM notifications
WHERE user_id = $1
  AND kind = 'matches';

-- name: DeleteUserDigestDeliveries :exec
DELETE FROM digest_deliveries
WHERE user_id = $1;
