-- Modify "student_profiles" table
ALTER TABLE "student_profiles" ADD COLUMN "match_batch_date" date NULL, ADD COLUMN "match_batches" integer NOT NULL DEFAULT 0;
