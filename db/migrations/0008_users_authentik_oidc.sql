-- Migration 0008: add Authentik OIDC identity linkage columns to users.
-- Allows OIDC-provisioned users without local passwords while preserving sales.user_id FK.
-- Idempotent and safe to run on every startup against existing databases.

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS external_sub VARCHAR(255) NULL,
    ADD COLUMN IF NOT EXISTS email VARCHAR(255) NULL;

ALTER TABLE users
    ALTER COLUMN password_hash DROP NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_external_sub
    ON users (external_sub)
    WHERE external_sub IS NOT NULL;
