-- Modify "refresh_tokens" table
ALTER TABLE "refresh_tokens" ADD COLUMN "rotated_at" timestamptz NULL;
