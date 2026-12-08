-- The field credentials_changed_at of the resource User: the instant of the last change that ends the user's keys (a password reset, the proof of an
-- address that had a password). The module stamps it with that change, in its transaction, and the verifier of a key refuses a key made before it, so
-- at the commit of the change every older key has stopped authenticating, whatever their number (the engine's deletes of the keys follow). A key
-- made after it is not touched. "z0 migrate diff" makes the same column from the field, so it is added only when it is not there; no row is filled
-- (no key is refused until the next change). Apply after the migration that creates the table users.
ALTER TABLE public.users ADD COLUMN IF NOT EXISTS credentials_changed_at timestamptz NULL;
