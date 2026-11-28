BEGIN;

ALTER TABLE tokens
  ALTER COLUMN token DROP DEFAULT,
  ALTER COLUMN expires_at DROP DEFAULT;
ALTER TABLE tokens
  ALTER COLUMN token TYPE bytea USING sha256(convert_to(token, 'UTF8')),
  ALTER COLUMN expires_at TYPE timestamptz USING expires_at AT TIME ZONE current_setting('TimeZone');
ALTER TABLE tokens RENAME COLUMN token TO token_hash;
ALTER TABLE tokens
  ADD CONSTRAINT token_hash_length CHECK (octet_length(token_hash) = 32),
  ALTER COLUMN expires_at SET DEFAULT '2100-01-01 00:00:00+00';

COMMIT;
