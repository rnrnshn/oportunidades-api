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
