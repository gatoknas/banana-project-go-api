-- Migration 0009: drop legacy local password_hash column from users.
-- Authentication is now exclusively handled by Authentik OIDC; local users table
-- remains a slim profile/audit projection preserving sales.user_id foreign keys.
-- Idempotent and safe to run on every startup.

ALTER TABLE users
    DROP COLUMN IF EXISTS password_hash;
