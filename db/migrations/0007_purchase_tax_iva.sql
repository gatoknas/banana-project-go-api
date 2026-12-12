-- Migration: add Colombian IVA tax tracking columns to purchases and purchase_details.
-- Option B: supports both whole-purchase IVA (header tax_amount) and optional per-line IVA (tax_rate / tax_amount).
-- Idempotent and safe to run on every startup against existing databases.

ALTER TABLE purchases
    ADD COLUMN IF NOT EXISTS tax_amount DECIMAL(12, 2) NOT NULL DEFAULT 0.00,
    ADD COLUMN IF NOT EXISTS tax_included BOOLEAN NOT NULL DEFAULT TRUE;

ALTER TABLE purchase_details
    ADD COLUMN IF NOT EXISTS tax_rate DECIMAL(5, 2) NOT NULL DEFAULT 0.00,
    ADD COLUMN IF NOT EXISTS tax_amount DECIMAL(12, 2) NOT NULL DEFAULT 0.00;
