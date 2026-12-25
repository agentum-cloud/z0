-- The field mfa_confirmed_at of the resource User: set when a second factor is confirmed, empty when it is removed or reset. The module writes it with
-- the factor (identity.mfa) in one transaction and leaves the event of that write (z0.Wrote); a row of session reads it with count(user ...).
-- "z0 migrate diff" makes the same column from the field, so it is added only when it is not there; the fill is the factors already confirmed (a
-- data change: no version bump, no event). Apply after the migration that creates the table users and after 20261208000000_identity_mfa.sql.
ALTER TABLE public.users ADD COLUMN IF NOT EXISTS mfa_confirmed_at timestamptz NULL;
UPDATE public.users u SET mfa_confirmed_at = f.confirmed_at FROM identity.mfa f
  WHERE f.user_id = u.id AND f.confirmed_at IS NOT NULL AND u.mfa_confirmed_at IS NULL;
