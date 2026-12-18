-- btree can't index ML-DSA-87 keys, which are over its row limit.
BEGIN;

-- Every login reads this table, so fail instead of queueing them behind us.
SET LOCAL lock_timeout = '5s';

ALTER TABLE public_keys DROP CONSTRAINT IF EXISTS unique_key_for_user;
DROP INDEX IF EXISTS public_keys_public_key_idx;

ALTER TABLE public_keys ALTER COLUMN public_key TYPE text;

CREATE INDEX IF NOT EXISTS public_keys_public_key_hash_idx ON public_keys USING hash (public_key);
CREATE UNIQUE INDEX IF NOT EXISTS public_keys_user_id_key_hash_idx ON public_keys (user_id, digest(public_key, 'sha256'));

COMMIT;
