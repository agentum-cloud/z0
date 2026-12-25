-- acr_values of an authorization request (RFC 9470 5): true when it asks a multi-factor login, which the code is then issued only for.
ALTER TABLE identity.auth_request ADD COLUMN acr_mfa boolean NOT NULL DEFAULT false;
