-- TOTP replay protection: the last accepted 30-second step per user. A code is
-- accepted only for a later step, so an observed code cannot be reused.
ALTER TABLE accounts_user ADD COLUMN IF NOT EXISTS totp_last_counter bigint;
