-- Modify "student_profiles" table
ALTER TABLE "student_profiles" ADD COLUMN "search_date" date NULL, ADD COLUMN "searches_used" smallint NOT NULL DEFAULT 0;
