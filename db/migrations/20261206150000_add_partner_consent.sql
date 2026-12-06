-- Modify "student_profiles" table
ALTER TABLE "student_profiles" ADD COLUMN "partner_consent_at" timestamptz NULL, ADD COLUMN "partner_consent_version" text NULL, ADD CONSTRAINT "student_profiles_partner_consent_pair" CHECK ((partner_consent_at IS NULL) = (partner_consent_version IS NULL));
-- Modify "consent_events" table
ALTER TABLE "consent_events" ADD COLUMN "purpose" text NOT NULL DEFAULT 'recommendations', ADD CONSTRAINT "consent_events_purpose_check" CHECK (purpose = ANY (ARRAY['recommendations'::text, 'partner_discovery'::text]));
