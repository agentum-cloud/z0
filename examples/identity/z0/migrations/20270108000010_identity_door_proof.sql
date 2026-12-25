-- The proof of an outside identity at a door (a sign-up, an accept of an invitation) works once: the digest of a used proof is kept until the proof's own end
-- (its exp, else its iat plus the freshness bound), so a stolen but live token cannot be replayed (ASVS 5.0 V10.5.1). Prune deletes the ended ones.
CREATE TABLE IF NOT EXISTS identity.proof_used (
  digest bytea PRIMARY KEY CHECK (length(digest) = 32),
  expires_at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS proof_used_expires ON identity.proof_used (expires_at);

-- The client a sign-up went through, kept with its challenge so that the verify asks the client's mode again: a client closed since the sign-up admits no verify.
ALTER TABLE identity.otp ADD COLUMN IF NOT EXISTS signup_client text NULL;
