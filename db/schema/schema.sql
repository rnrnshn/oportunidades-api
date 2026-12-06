CREATE OR REPLACE FUNCTION set_updated_at()
RETURNS trigger AS $$
BEGIN
  NEW.updated_at = NOW();
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TABLE users (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  email TEXT NOT NULL,
  password_hash TEXT NOT NULL,
  role TEXT NOT NULL DEFAULT 'user' CHECK (role IN ('user', 'mentor', 'cms_partner', 'admin')),
  name TEXT NOT NULL,
  avatar_url TEXT,
  email_verified_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  deleted_at TIMESTAMPTZ,
  suspended_at TIMESTAMPTZ,
  suspended_by UUID REFERENCES users(id),
  suspension_reason TEXT,
  CONSTRAINT users_email_unique UNIQUE (email)
);

CREATE INDEX users_role_idx ON users (role) WHERE deleted_at IS NULL;
CREATE INDEX users_deleted_at_idx ON users (deleted_at);

CREATE TABLE user_invites (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  email TEXT NOT NULL,
  name TEXT NOT NULL,
  role TEXT NOT NULL CHECK (role IN ('admin', 'cms_partner')),
  token_hash TEXT NOT NULL,
  invited_by UUID NOT NULL REFERENCES users(id),
  expires_at TIMESTAMPTZ NOT NULL,
  accepted_at TIMESTAMPTZ,
  revoked_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT user_invites_token_hash_unique UNIQUE (token_hash)
);

CREATE INDEX user_invites_pending_idx ON user_invites (lower(email)) WHERE accepted_at IS NULL AND revoked_at IS NULL;

CREATE TABLE audit_events (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  actor_id UUID REFERENCES users(id),
  action TEXT NOT NULL CHECK (action IN ('role_changed', 'suspended', 'unsuspended', 'invite_sent', 'invite_resent', 'invite_revoked', 'invite_accepted')),
  target_user_id UUID REFERENCES users(id),
  data JSONB NOT NULL DEFAULT '{}'::jsonb,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX audit_events_target_idx ON audit_events (target_user_id, created_at DESC);

CREATE TABLE refresh_tokens (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id UUID NOT NULL REFERENCES users(id),
  token_hash TEXT NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  revoked_at TIMESTAMPTZ,
  -- Set when a refresh replaced this token. It stays usable for a short grace period (see auth.Service.Refresh).
  rotated_at TIMESTAMPTZ,
  deleted_at TIMESTAMPTZ,
  CONSTRAINT refresh_tokens_token_hash_unique UNIQUE (token_hash)
);

CREATE INDEX refresh_tokens_user_id_idx ON refresh_tokens (user_id) WHERE deleted_at IS NULL;
CREATE INDEX refresh_tokens_expires_at_idx ON refresh_tokens (expires_at) WHERE deleted_at IS NULL;
CREATE INDEX refresh_tokens_deleted_at_idx ON refresh_tokens (deleted_at);

CREATE TABLE auth_action_tokens (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id UUID NOT NULL REFERENCES users(id),
  purpose TEXT NOT NULL CHECK (purpose IN ('password_reset', 'email_verification')),
  token_hash TEXT NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL,
  consumed_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  deleted_at TIMESTAMPTZ,
  CONSTRAINT auth_action_tokens_token_hash_unique UNIQUE (token_hash)
);

CREATE INDEX auth_action_tokens_user_id_idx ON auth_action_tokens (user_id) WHERE deleted_at IS NULL;
CREATE INDEX auth_action_tokens_purpose_idx ON auth_action_tokens (purpose) WHERE deleted_at IS NULL;
CREATE INDEX auth_action_tokens_expires_at_idx ON auth_action_tokens (expires_at) WHERE deleted_at IS NULL;
CREATE INDEX auth_action_tokens_deleted_at_idx ON auth_action_tokens (deleted_at);

CREATE TABLE universities (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  slug TEXT NOT NULL,
  name TEXT NOT NULL,
  type TEXT NOT NULL CHECK (type IN ('publica', 'privada', 'instituto', 'academia')),
  province TEXT NOT NULL,
  city TEXT,
  country TEXT NOT NULL DEFAULT 'Mozambique',
  description TEXT,
  logo_url TEXT,
  campus_image_url TEXT,
  website TEXT,
  email TEXT,
  phone TEXT,
  founded_year INTEGER CHECK (founded_year IS NULL OR founded_year > 0),
  address TEXT,
  map_url TEXT,
  academic_calendar TEXT,
  student_count INTEGER CHECK (student_count IS NULL OR student_count >= 0),
  admissions_deadline DATE,
  tags TEXT[] NOT NULL DEFAULT '{}',
  verified BOOLEAN NOT NULL DEFAULT FALSE,
  verified_at TIMESTAMPTZ,
  created_by UUID REFERENCES users(id),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  deleted_at TIMESTAMPTZ,
  CONSTRAINT universities_slug_unique UNIQUE (slug)
);

CREATE INDEX universities_name_idx ON universities (name) WHERE deleted_at IS NULL;
CREATE INDEX universities_province_idx ON universities (province) WHERE deleted_at IS NULL;
CREATE INDEX universities_type_idx ON universities (type) WHERE deleted_at IS NULL;
CREATE INDEX universities_verified_idx ON universities (verified) WHERE deleted_at IS NULL;
CREATE INDEX universities_deleted_at_idx ON universities (deleted_at);

CREATE TABLE university_fees (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  university_id UUID NOT NULL REFERENCES universities(id),
  label TEXT NOT NULL,
  value TEXT NOT NULL,
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  deleted_at TIMESTAMPTZ
);

CREATE INDEX university_fees_university_id_idx ON university_fees (university_id) WHERE deleted_at IS NULL;
CREATE INDEX university_fees_sort_order_idx ON university_fees (sort_order) WHERE deleted_at IS NULL;
CREATE INDEX university_fees_deleted_at_idx ON university_fees (deleted_at);

CREATE TABLE university_scholarships (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  university_id UUID NOT NULL REFERENCES universities(id),
  name TEXT NOT NULL,
  amount TEXT,
  status TEXT NOT NULL,
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  deleted_at TIMESTAMPTZ
);

CREATE INDEX university_scholarships_university_id_idx ON university_scholarships (university_id) WHERE deleted_at IS NULL;
CREATE INDEX university_scholarships_sort_order_idx ON university_scholarships (sort_order) WHERE deleted_at IS NULL;
CREATE INDEX university_scholarships_deleted_at_idx ON university_scholarships (deleted_at);

CREATE TABLE courses (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  slug TEXT NOT NULL,
  university_id UUID NOT NULL REFERENCES universities(id),
  name TEXT NOT NULL,
  area TEXT NOT NULL,
  level TEXT NOT NULL CHECK (level IN ('licenciatura', 'mestrado', 'doutoramento', 'tecnico_medio', 'cet')),
  regime TEXT NOT NULL CHECK (regime IN ('presencial', 'distancia', 'misto')),
  duration_years INTEGER CHECK (duration_years IS NULL OR duration_years > 0),
  annual_fee NUMERIC(12,2) CHECK (annual_fee IS NULL OR annual_fee >= 0),
  entry_requirements TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  deleted_at TIMESTAMPTZ,
  CONSTRAINT courses_slug_unique UNIQUE (slug)
);

CREATE INDEX courses_university_id_idx ON courses (university_id) WHERE deleted_at IS NULL;
CREATE INDEX courses_area_idx ON courses (area) WHERE deleted_at IS NULL;
CREATE INDEX courses_level_idx ON courses (level) WHERE deleted_at IS NULL;
CREATE INDEX courses_regime_idx ON courses (regime) WHERE deleted_at IS NULL;
CREATE INDEX courses_deleted_at_idx ON courses (deleted_at);

CREATE TABLE opportunities (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  slug TEXT NOT NULL,
  title TEXT NOT NULL,
  type TEXT NOT NULL CHECK (type IN ('bolsa', 'estagio', 'emprego', 'intercambio', 'workshop', 'competicao')),
  entity_name TEXT NOT NULL,
  description TEXT NOT NULL,
  requirements TEXT,
  deadline TIMESTAMPTZ,
  apply_url TEXT,
  external_url_label TEXT,
  country TEXT NOT NULL,
  location TEXT,
  is_remote BOOLEAN NOT NULL DEFAULT FALSE,
  language TEXT,
  area TEXT,
  hero_image_url TEXT,
  provider_logo_url TEXT,
  amount_min NUMERIC(12,2) CHECK (amount_min IS NULL OR amount_min >= 0),
  amount_max NUMERIC(12,2) CHECK (amount_max IS NULL OR amount_max >= 0),
  amount_currency TEXT NOT NULL DEFAULT 'MZN',
  coverage TEXT[] NOT NULL DEFAULT '{}',
  eligibility TEXT,
  application_process TEXT,
  degree_level TEXT,
  program_area TEXT,
  is_active BOOLEAN NOT NULL DEFAULT FALSE,
  published_by UUID REFERENCES users(id),
  verified BOOLEAN NOT NULL DEFAULT FALSE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  deleted_at TIMESTAMPTZ,
  CONSTRAINT opportunities_slug_unique UNIQUE (slug)
);

CREATE INDEX opportunities_type_idx ON opportunities (type) WHERE deleted_at IS NULL;
CREATE INDEX opportunities_area_idx ON opportunities (area) WHERE deleted_at IS NULL;
CREATE INDEX opportunities_country_idx ON opportunities (country) WHERE deleted_at IS NULL;
CREATE INDEX opportunities_deadline_idx ON opportunities (deadline) WHERE deleted_at IS NULL;
CREATE INDEX opportunities_is_active_idx ON opportunities (is_active) WHERE deleted_at IS NULL;
CREATE INDEX opportunities_verified_idx ON opportunities (verified) WHERE deleted_at IS NULL;
CREATE INDEX opportunities_deleted_at_idx ON opportunities (deleted_at);

CREATE TABLE articles (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  slug TEXT NOT NULL,
  title TEXT NOT NULL,
  excerpt TEXT,
  content TEXT NOT NULL,
  content_json JSONB,
  cover_image_url TEXT,
  type TEXT NOT NULL CHECK (type IN ('editorial', 'news', 'guide')),
  status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'in_review', 'published', 'archived')),
  source_name TEXT,
  source_url TEXT,
  seo_title TEXT,
  seo_description TEXT,
  is_featured BOOLEAN NOT NULL DEFAULT FALSE,
  author_id UUID NOT NULL REFERENCES users(id),
  published_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  deleted_at TIMESTAMPTZ,
  CONSTRAINT articles_slug_unique UNIQUE (slug)
);

CREATE INDEX articles_type_idx ON articles (type) WHERE deleted_at IS NULL;
CREATE INDEX articles_status_idx ON articles (status) WHERE deleted_at IS NULL;
CREATE INDEX articles_is_featured_idx ON articles (is_featured) WHERE deleted_at IS NULL;
CREATE INDEX articles_published_at_idx ON articles (published_at) WHERE deleted_at IS NULL;
CREATE INDEX articles_author_id_idx ON articles (author_id) WHERE deleted_at IS NULL;
CREATE INDEX articles_deleted_at_idx ON articles (deleted_at);

CREATE TABLE mentor_profiles (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id UUID NOT NULL REFERENCES users(id),
  headline TEXT NOT NULL,
  bio TEXT NOT NULL,
  expertise TEXT NOT NULL,
  availability TEXT,
  is_active BOOLEAN NOT NULL DEFAULT TRUE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  deleted_at TIMESTAMPTZ,
  CONSTRAINT mentor_profiles_user_id_unique UNIQUE (user_id)
);

CREATE INDEX mentor_profiles_user_id_idx ON mentor_profiles (user_id) WHERE deleted_at IS NULL;
CREATE INDEX mentor_profiles_is_active_idx ON mentor_profiles (is_active) WHERE deleted_at IS NULL;
CREATE INDEX mentor_profiles_deleted_at_idx ON mentor_profiles (deleted_at);

CREATE TABLE mentorship_sessions (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  mentor_id UUID NOT NULL REFERENCES users(id),
  requester_id UUID NOT NULL REFERENCES users(id),
  message TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'accepted', 'rejected', 'completed', 'cancelled')),
  scheduled_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  deleted_at TIMESTAMPTZ
);

CREATE INDEX mentorship_sessions_mentor_id_idx ON mentorship_sessions (mentor_id) WHERE deleted_at IS NULL;
CREATE INDEX mentorship_sessions_requester_id_idx ON mentorship_sessions (requester_id) WHERE deleted_at IS NULL;
CREATE INDEX mentorship_sessions_status_idx ON mentorship_sessions (status) WHERE deleted_at IS NULL;
CREATE INDEX mentorship_sessions_deleted_at_idx ON mentorship_sessions (deleted_at);

CREATE TABLE saved_opportunities (
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  opportunity_id UUID NOT NULL REFERENCES opportunities(id) ON DELETE CASCADE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (user_id, opportunity_id)
);

CREATE INDEX saved_opportunities_user_created_idx ON saved_opportunities (user_id, created_at DESC);

-- Student matching (docs/plans/student-matching.md). New user-owned rows cascade on a hard user delete.

-- Portuguese country names as stored in opportunities.country (admin dropdown, pt-PT) mapped to ISO 3166-1 alpha-2.
CREATE TABLE country_names (
  name TEXT PRIMARY KEY,
  code TEXT NOT NULL CHECK (code ~ '^[A-Z]{2}$')
);

CREATE TABLE student_profiles (
  user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  location TEXT,
  country_code TEXT CHECK (country_code ~ '^[A-Z]{2}$'),
  open_to_remote BOOLEAN NOT NULL DEFAULT FALSE,
  degree_level TEXT,
  institution TEXT,
  course TEXT,
  graduation_year INTEGER CHECK (graduation_year IS NULL OR graduation_year BETWEEN 1950 AND 2100),
  areas TEXT[] NOT NULL DEFAULT '{}',
  skills TEXT[] NOT NULL DEFAULT '{}',
  languages TEXT[] NOT NULL DEFAULT '{}',
  experience JSONB NOT NULL DEFAULT '[]'::jsonb,
  summary TEXT,
  consent_at TIMESTAMPTZ,
  consent_version TEXT,
  matching_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  notify_email BOOLEAN NOT NULL DEFAULT FALSE,
  notify_email_enabled_at TIMESTAMPTZ,
  profile_version INTEGER NOT NULL DEFAULT 1,
  match_due_at TIMESTAMPTZ,
  match_request_seq BIGINT NOT NULL DEFAULT 0,
  match_lease_until TIMESTAMPTZ,
  match_attempts INTEGER NOT NULL DEFAULT 0,
  match_last_error TEXT,
  last_matched_at TIMESTAMPTZ,
  -- Ranking batches run on match_batch_date (Africa/Maputo); at most 3 per day.
  match_batch_date DATE,
  match_batches INTEGER NOT NULL DEFAULT 0,
  -- Optional, separate consent: partners may see, search and contact this profile (R8). Nothing reads it yet.
  partner_consent_at TIMESTAMPTZ,
  partner_consent_version TEXT,
  -- On-site search quota: searches_used counts the searches reserved on search_date (Africa/Maputo).
  search_date DATE,
  searches_used SMALLINT NOT NULL DEFAULT 0,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT student_profiles_consent_pair CHECK ((consent_at IS NULL) = (consent_version IS NULL)),
  CONSTRAINT student_profiles_partner_consent_pair CHECK ((partner_consent_at IS NULL) = (partner_consent_version IS NULL)),
  CONSTRAINT student_profiles_matching_needs_consent CHECK (NOT matching_enabled OR consent_at IS NOT NULL),
  CONSTRAINT student_profiles_email_enabled_at CHECK (NOT notify_email OR notify_email_enabled_at IS NOT NULL)
);

CREATE INDEX student_profiles_match_due_idx ON student_profiles (match_due_at) WHERE match_due_at IS NOT NULL;

CREATE TABLE consent_events (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  action TEXT NOT NULL CHECK (action IN ('given', 'withdrawn', 'deleted')),
  consent_version TEXT,
  purpose TEXT NOT NULL DEFAULT 'recommendations' CHECK (purpose IN ('recommendations', 'partner_discovery')),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX consent_events_user_created_idx ON consent_events (user_id, created_at DESC);

CREATE TABLE job_sources (
  key TEXT PRIMARY KEY CHECK (key ~ '^[a-z0-9_]+$'),
  name TEXT NOT NULL,
  base_url TEXT NOT NULL,
  allowed_hosts TEXT[] NOT NULL CHECK (cardinality(allowed_hosts) > 0),
  active BOOLEAN NOT NULL DEFAULT FALSE,
  terms_reviewed_at TIMESTAMPTZ,
  terms_notes TEXT,
  last_success_at TIMESTAMPTZ,
  last_error TEXT,
  consecutive_failures INTEGER NOT NULL DEFAULT 0,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT job_sources_active_needs_terms CHECK (NOT active OR terms_reviewed_at IS NOT NULL)
);

-- company_key_of normalizes a company name so spellings of one company group together:
-- accents and punctuation removed, lower case, legal suffixes (Lda, S.A., Limitada…) dropped.
CREATE FUNCTION company_key_of(name TEXT) RETURNS TEXT
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
  SELECT NULLIF(btrim(regexp_replace(regexp_replace(regexp_replace(
    lower(translate(COALESCE(name, ''),
      'ÁÀÂÃÄáàâãäÉÈÊËéèêëÍÌÎÏíìîïÓÒÔÕÖóòôõöÚÙÛÜúùûüÇçÑñ',
      'AAAAAaaaaaEEEEeeeeIIIIiiiiOOOOOoooooUUUUuuuuCcNn')),
    '[^a-z0-9]+', ' ', 'g'),
    '(^| )(lda|limitada|sa|s a|sarl|ltd|limited|inc|plc|ep|e p|su)( |$)', ' ', 'g'),
    ' +', ' ', 'g')), '')
$$;

CREATE TABLE external_vacancies (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  source_key TEXT NOT NULL REFERENCES job_sources(key),
  url TEXT NOT NULL,
  title TEXT NOT NULL,
  company TEXT,
  location TEXT,
  country_code TEXT CHECK (country_code ~ '^[A-Z]{2}$'),
  is_remote BOOLEAN NOT NULL DEFAULT FALSE,
  area TEXT,
  description TEXT NOT NULL,
  deadline TIMESTAMPTZ,
  content_hash TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'expired', 'hidden', 'promoted')),
  promoted_opportunity_id UUID REFERENCES opportunities(id) ON DELETE SET NULL,
  first_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  expires_at TIMESTAMPTZ,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  company_key TEXT GENERATED ALWAYS AS (company_key_of(company)) STORED,
  CONSTRAINT external_vacancies_url_unique UNIQUE (url)
);

CREATE INDEX external_vacancies_active_idx ON external_vacancies (first_seen_at DESC) WHERE status = 'active';
CREATE INDEX external_vacancies_source_idx ON external_vacancies (source_key, last_seen_at DESC);
CREATE INDEX external_vacancies_company_idx ON external_vacancies (company_key, first_seen_at DESC) WHERE company_key IS NOT NULL;

-- Sitemap URLs that were not job vacancies; rechecked only when the sitemap lastmod is newer.
CREATE TABLE skipped_vacancy_urls (
  url TEXT PRIMARY KEY,
  source_key TEXT NOT NULL REFERENCES job_sources(key),
  reason TEXT NOT NULL CHECK (reason IN ('not_a_job', 'invalid')),
  skipped_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX skipped_vacancy_urls_skipped_at_idx ON skipped_vacancy_urls (skipped_at);

CREATE TABLE matches (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  opportunity_id UUID REFERENCES opportunities(id) ON DELETE CASCADE,
  external_vacancy_id UUID REFERENCES external_vacancies(id) ON DELETE CASCADE,
  score SMALLINT NOT NULL CHECK (score BETWEEN 0 AND 100),
  reason TEXT NOT NULL,
  item_hash TEXT NOT NULL,
  profile_version INTEGER NOT NULL,
  computed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  status TEXT NOT NULL DEFAULT 'new' CHECK (status IN ('new', 'seen', 'dismissed')),
  in_app_notified_at TIMESTAMPTZ,
  digest_date DATE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT matches_one_target CHECK (num_nonnulls(opportunity_id, external_vacancy_id) = 1)
);

CREATE UNIQUE INDEX matches_user_opportunity_unique ON matches (user_id, opportunity_id) WHERE opportunity_id IS NOT NULL;
CREATE UNIQUE INDEX matches_user_external_unique ON matches (user_id, external_vacancy_id) WHERE external_vacancy_id IS NOT NULL;
CREATE INDEX matches_user_list_idx ON matches (user_id, status, score DESC);
CREATE INDEX matches_external_vacancy_idx ON matches (external_vacancy_id) WHERE external_vacancy_id IS NOT NULL;
CREATE INDEX matches_opportunity_idx ON matches (opportunity_id) WHERE opportunity_id IS NOT NULL;

-- company_matches are companies that have been hiring in the student's areas (see docs/plans/cv-job-search.md).
-- vacancy_ids holds the active vacancies used as evidence when the company was ranked.
CREATE TABLE company_matches (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  company_key TEXT NOT NULL,
  display_name TEXT NOT NULL,
  score SMALLINT NOT NULL CHECK (score BETWEEN 0 AND 100),
  reason TEXT NOT NULL,
  vacancy_ids UUID[] NOT NULL DEFAULT '{}',
  status TEXT NOT NULL DEFAULT 'new' CHECK (status IN ('new', 'seen', 'dismissed')),
  dismissed_at TIMESTAMPTZ,
  profile_version INTEGER NOT NULL,
  computed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT company_matches_user_company_unique UNIQUE (user_id, company_key),
  CONSTRAINT company_matches_dismissed_at CHECK ((status = 'dismissed') = (dismissed_at IS NOT NULL))
);

CREATE INDEX company_matches_user_list_idx ON company_matches (user_id, status, score DESC);

-- events are first-party product events tied to the account (R9): no third-party analytics.
-- subject_type/subject_id name the vacancy or company an event is about, when there is one.
CREATE TABLE events (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name TEXT NOT NULL CHECK (name IN ('signed_up', 'profile_ready', 'search_started', 'search_completed', 'result_opened', 'result_saved', 'apply_clicked')),
  subject_type TEXT CHECK (subject_type IN ('opportunity', 'external', 'company')),
  subject_id UUID,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT events_subject_pair CHECK ((subject_type IS NULL) = (subject_id IS NULL))
);

CREATE INDEX events_created_idx ON events (created_at DESC);
CREATE INDEX events_subject_idx ON events (subject_type, subject_id, name) WHERE subject_id IS NOT NULL;

CREATE TABLE saved_external_vacancies (
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  external_vacancy_id UUID NOT NULL REFERENCES external_vacancies(id) ON DELETE CASCADE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (user_id, external_vacancy_id)
);

CREATE INDEX saved_external_vacancies_user_created_idx ON saved_external_vacancies (user_id, created_at DESC);
CREATE INDEX saved_external_vacancies_vacancy_idx ON saved_external_vacancies (external_vacancy_id);

CREATE TABLE notifications (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('matches')),
  title TEXT NOT NULL,
  body TEXT NOT NULL,
  link TEXT,
  dedupe_key TEXT NOT NULL,
  read_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT notifications_user_dedupe_unique UNIQUE (user_id, dedupe_key)
);

CREATE INDEX notifications_user_created_idx ON notifications (user_id, created_at DESC);
CREATE INDEX notifications_user_unread_idx ON notifications (user_id) WHERE read_at IS NULL;

CREATE TABLE worker_runs (
  step TEXT NOT NULL CHECK (step IN ('discover', 'enqueue', 'plan_digests', 'cleanup')),
  run_date DATE NOT NULL,
  status TEXT NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'done', 'failed')),
  lease_until TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  attempts INTEGER NOT NULL DEFAULT 0,
  started_at TIMESTAMPTZ,
  finished_at TIMESTAMPTZ,
  error TEXT,
  PRIMARY KEY (step, run_date)
);

CREATE TABLE digest_deliveries (
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  digest_date DATE NOT NULL,
  match_ids UUID[] NOT NULL CHECK (cardinality(match_ids) > 0),
  subject TEXT NOT NULL,
  html TEXT NOT NULL,
  text TEXT NOT NULL,
  idempotency_key TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'failed', 'uncertain', 'cancelled')),
  resend_id TEXT,
  attempts INTEGER NOT NULL DEFAULT 0,
  first_attempt_at TIMESTAMPTZ,
  last_error TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (user_id, digest_date),
  CONSTRAINT digest_deliveries_idempotency_key_unique UNIQUE (idempotency_key)
);

CREATE INDEX digest_deliveries_sendable_idx ON digest_deliveries (created_at) WHERE status IN ('pending', 'failed');

CREATE TABLE reports (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  reporter_id UUID REFERENCES users(id),
  entity_type TEXT NOT NULL CHECK (entity_type IN ('university', 'course', 'opportunity')),
  entity_id UUID NOT NULL,
  reason TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'reviewed', 'resolved', 'dismissed')),
  reviewed_by UUID REFERENCES users(id),
  moderation_notes TEXT,
  resolved_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  deleted_at TIMESTAMPTZ
);

CREATE INDEX reports_reporter_id_idx ON reports (reporter_id) WHERE deleted_at IS NULL;
CREATE INDEX reports_reviewed_by_idx ON reports (reviewed_by) WHERE deleted_at IS NULL;
CREATE INDEX reports_entity_lookup_idx ON reports (entity_type, entity_id) WHERE deleted_at IS NULL;
CREATE INDEX reports_status_idx ON reports (status) WHERE deleted_at IS NULL;
CREATE INDEX reports_deleted_at_idx ON reports (deleted_at);

CREATE TRIGGER users_set_updated_at
BEFORE UPDATE ON users
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER refresh_tokens_set_updated_at
BEFORE UPDATE ON refresh_tokens
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER auth_action_tokens_set_updated_at
BEFORE UPDATE ON auth_action_tokens
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER universities_set_updated_at
BEFORE UPDATE ON universities
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER university_fees_set_updated_at
BEFORE UPDATE ON university_fees
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER university_scholarships_set_updated_at
BEFORE UPDATE ON university_scholarships
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER courses_set_updated_at
BEFORE UPDATE ON courses
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER opportunities_set_updated_at
BEFORE UPDATE ON opportunities
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER articles_set_updated_at
BEFORE UPDATE ON articles
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER mentor_profiles_set_updated_at
BEFORE UPDATE ON mentor_profiles
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER mentorship_sessions_set_updated_at
BEFORE UPDATE ON mentorship_sessions
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER reports_set_updated_at
BEFORE UPDATE ON reports
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER student_profiles_set_updated_at
BEFORE UPDATE ON student_profiles
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER job_sources_set_updated_at
BEFORE UPDATE ON job_sources
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER external_vacancies_set_updated_at
BEFORE UPDATE ON external_vacancies
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER matches_set_updated_at
BEFORE UPDATE ON matches
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER notifications_set_updated_at
BEFORE UPDATE ON notifications
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER digest_deliveries_set_updated_at
BEFORE UPDATE ON digest_deliveries
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();
