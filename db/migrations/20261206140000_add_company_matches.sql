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

-- Modify "external_vacancies" table
ALTER TABLE "external_vacancies" ADD COLUMN "company_key" text GENERATED ALWAYS AS (company_key_of(company)) STORED;
CREATE INDEX "external_vacancies_company_idx" ON "external_vacancies" ("company_key", "first_seen_at" DESC) WHERE (company_key IS NOT NULL);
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
