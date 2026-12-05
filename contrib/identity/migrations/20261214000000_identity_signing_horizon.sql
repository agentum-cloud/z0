-- The horizon of the signing keys: the instant until which a client may still hold a JWKS answer that announced a longer max-age than the
-- setting identity.keys.jwks_max_age says now. A next key does not sign before it (not_before = the later of its published time and the
-- horizon). The module writes one row: max_age_ms is the value of the setting it last saw, and when it sees another value the horizon
-- becomes the later of itself and the instant of the sight plus the value it saw before. The first sight, after this upgrade, starts it at
-- the instant of the sight plus the value seen: the answers sent before announced it too. Rotate asks it again. One row, never deleted.
CREATE TABLE identity.signing_horizon (
  id boolean PRIMARY KEY DEFAULT true CHECK (id),
  max_age_ms bigint NOT NULL,
  horizon timestamptz
);
