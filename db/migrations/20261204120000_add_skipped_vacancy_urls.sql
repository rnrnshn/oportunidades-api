-- Sitemap URLs that were not job vacancies; rechecked only when the sitemap lastmod is newer.
CREATE TABLE skipped_vacancy_urls (
  url TEXT PRIMARY KEY,
  source_key TEXT NOT NULL REFERENCES job_sources(key),
  reason TEXT NOT NULL CHECK (reason IN ('not_a_job', 'invalid')),
  skipped_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX skipped_vacancy_urls_skipped_at_idx ON skipped_vacancy_urls (skipped_at);
