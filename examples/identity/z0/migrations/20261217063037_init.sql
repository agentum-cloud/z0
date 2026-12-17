-- Drop view outbox_messages
DROP VIEW IF EXISTS outbox_messages;
-- Create "users" table
CREATE TABLE "users" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "email" text NOT NULL,
  "email_key" text NOT NULL,
  "email_verified_at" timestamptz NULL,
  "disabled_at" timestamptz NULL,
  "mfa_confirmed_at" timestamptz NULL,
  "recovery_left" bigint NULL,
  "mfa_pending_until" timestamptz NULL,
  "mfa_locked_until" timestamptz NULL,
  "credentials_changed_at" timestamptz NULL,
  "sessions_valid_after" timestamptz NULL,
  "factors_reset_at" timestamptz NULL,
  "display_name" text NULL,
  PRIMARY KEY ("id")
);
-- Create index "users_email_key_key" to table: "users"
CREATE UNIQUE INDEX "users_email_key_key" ON "users" ("email_key") WHERE (deleted_at IS NULL);
-- Create index "users_created_at_id_idx" to table: "users"
CREATE INDEX "users_created_at_id_idx" ON "users" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "users_updated_at_id_idx" to table: "users"
CREATE INDEX "users_updated_at_id_idx" ON "users" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "users_email_created_at_id_idx" to table: "users"
CREATE INDEX "users_email_created_at_id_idx" ON "users" ("email", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "notes" table
CREATE TABLE "notes" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "text" text NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "notes_created_at_id_idx" to table: "notes"
CREATE INDEX "notes_created_at_id_idx" ON "notes" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "notes_updated_at_id_idx" to table: "notes"
CREATE INDEX "notes_updated_at_id_idx" ON "notes" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create "api_keys" table
CREATE TABLE "api_keys" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "name" text NOT NULL,
  "prefix" text NULL,
  "scopes" text NOT NULL,
  "audience" text NOT NULL,
  "expires_at" timestamptz NULL,
  "last_used_at" timestamptz NULL,
  "minted_by_family" text NULL,
  "kind" text NULL,
  "status" text NOT NULL,
  "digest" text NULL,
  "minted_by_token" text NOT NULL,
  "actor_id" uuid NULL,
  PRIMARY KEY ("id")
);
-- Create index "api_keys_digest_key" to table: "api_keys"
CREATE UNIQUE INDEX "api_keys_digest_key" ON "api_keys" ("digest") WHERE (deleted_at IS NULL);
-- Create index "api_keys_created_at_id_idx" to table: "api_keys"
CREATE INDEX "api_keys_created_at_id_idx" ON "api_keys" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "api_keys_updated_at_id_idx" to table: "api_keys"
CREATE INDEX "api_keys_updated_at_id_idx" ON "api_keys" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "api_keys_actor_id_created_at_id_idx" to table: "api_keys"
CREATE INDEX "api_keys_actor_id_created_at_id_idx" ON "api_keys" ("actor_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "invitations" table
CREATE TABLE "invitations" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "email" text NOT NULL,
  "state" text NOT NULL,
  "expires_at" timestamptz NOT NULL,
  "sent_at" timestamptz NULL,
  "token_hash" text NULL,
  PRIMARY KEY ("id")
);
-- Create index "invitations_created_at_id_idx" to table: "invitations"
CREATE INDEX "invitations_created_at_id_idx" ON "invitations" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "invitations_updated_at_id_idx" to table: "invitations"
CREATE INDEX "invitations_updated_at_id_idx" ON "invitations" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "invitations_email_created_at_id_idx" to table: "invitations"
CREATE INDEX "invitations_email_created_at_id_idx" ON "invitations" ("email", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "invitations_state_created_at_id_idx" to table: "invitations"
CREATE INDEX "invitations_state_created_at_id_idx" ON "invitations" ("state", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "invitations_token_hash_idx" to table: "invitations"
CREATE INDEX "invitations_token_hash_idx" ON "invitations" ("token_hash") WHERE (deleted_at IS NULL);
-- Create "signing_keys" table
CREATE TABLE "signing_keys" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "kid" text NOT NULL,
  "alg" text NOT NULL,
  "public_jwk" jsonb NOT NULL,
  "private_enc" text NOT NULL,
  "status" text NOT NULL,
  "not_before" timestamptz NOT NULL,
  "retire_at" timestamptz NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "signing_keys_alg_status_key" EXCLUDE ("alg" WITH =, "status" WITH =) WHERE ((status = ANY (ARRAY['active'::text, 'next'::text])) AND (deleted_at IS NULL)) DEFERRABLE INITIALLY DEFERRED
);
-- Create index "signing_keys_kid_key" to table: "signing_keys"
CREATE UNIQUE INDEX "signing_keys_kid_key" ON "signing_keys" ("kid") WHERE (deleted_at IS NULL);
-- Create index "signing_keys_created_at_id_idx" to table: "signing_keys"
CREATE INDEX "signing_keys_created_at_id_idx" ON "signing_keys" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "signing_keys_updated_at_id_idx" to table: "signing_keys"
CREATE INDEX "signing_keys_updated_at_id_idx" ON "signing_keys" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "signing_keys_alg_created_at_id_idx" to table: "signing_keys"
CREATE INDEX "signing_keys_alg_created_at_id_idx" ON "signing_keys" ("alg", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "signing_keys_status_created_at_id_idx" to table: "signing_keys"
CREATE INDEX "signing_keys_status_created_at_id_idx" ON "signing_keys" ("status", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "oauth_clients" table
CREATE TABLE "oauth_clients" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "client_id" text NULL,
  "name" text NOT NULL,
  "redirect_uris" jsonb NOT NULL,
  "post_logout_redirect_uris" jsonb NULL,
  "allowed_scopes" text NOT NULL,
  "kind_ceiling" text NOT NULL,
  "token_endpoint_auth_method" text NOT NULL,
  "id_token_alg" text NULL,
  "pkce_required" boolean NOT NULL,
  "trusted" boolean NOT NULL,
  "source" text NOT NULL,
  "resource" text NULL,
  "signup" text NULL,
  "actor_id" uuid NULL,
  PRIMARY KEY ("id")
);
-- Create index "oauth_clients_client_id_key" to table: "oauth_clients"
CREATE UNIQUE INDEX "oauth_clients_client_id_key" ON "oauth_clients" ("client_id") WHERE (deleted_at IS NULL);
-- Create index "oauth_clients_resource_key" to table: "oauth_clients"
CREATE UNIQUE INDEX "oauth_clients_resource_key" ON "oauth_clients" ("resource") WHERE (deleted_at IS NULL);
-- Create index "oauth_clients_created_at_id_idx" to table: "oauth_clients"
CREATE INDEX "oauth_clients_created_at_id_idx" ON "oauth_clients" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_clients_updated_at_id_idx" to table: "oauth_clients"
CREATE INDEX "oauth_clients_updated_at_id_idx" ON "oauth_clients" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_clients_kind_ceiling_created_at_id_idx" to table: "oauth_clients"
CREATE INDEX "oauth_clients_kind_ceiling_created_at_id_idx" ON "oauth_clients" ("kind_ceiling", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_clients_signup_created_at_id_idx" to table: "oauth_clients"
CREATE INDEX "oauth_clients_signup_created_at_id_idx" ON "oauth_clients" ("signup", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_clients_actor_id_created_at_id_idx" to table: "oauth_clients"
CREATE INDEX "oauth_clients_actor_id_created_at_id_idx" ON "oauth_clients" ("actor_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "oauth_client_secrets" table
CREATE TABLE "oauth_client_secrets" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "secret" text NULL,
  "secret_previous" text NULL,
  "secret_previous_until" timestamptz NULL,
  "oauth_client_id" uuid NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "oauth_client_secrets_secret_key" to table: "oauth_client_secrets"
CREATE UNIQUE INDEX "oauth_client_secrets_secret_key" ON "oauth_client_secrets" ("secret") WHERE (deleted_at IS NULL);
-- Create index "oauth_client_secrets_oauth_client_id_key" to table: "oauth_client_secrets"
CREATE UNIQUE INDEX "oauth_client_secrets_oauth_client_id_key" ON "oauth_client_secrets" ("oauth_client_id") WHERE (deleted_at IS NULL);
-- Create index "oauth_client_secrets_created_at_id_idx" to table: "oauth_client_secrets"
CREATE INDEX "oauth_client_secrets_created_at_id_idx" ON "oauth_client_secrets" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_client_secrets_updated_at_id_idx" to table: "oauth_client_secrets"
CREATE INDEX "oauth_client_secrets_updated_at_id_idx" ON "oauth_client_secrets" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create "oauth_grants" table
CREATE TABLE "oauth_grants" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "client_id" text NOT NULL,
  "scopes" text NOT NULL,
  "audience" text NOT NULL,
  "consent_kind" text NOT NULL,
  "consent_amr" text NULL,
  "consent_auth_time" timestamptz NULL,
  "revoked_at" timestamptz NULL,
  "actor_id" uuid NOT NULL,
  "oauth_client_id" uuid NULL,
  PRIMARY KEY ("id")
);
-- Create index "oauth_grants_actor_id_client_id_audience_key" to table: "oauth_grants"
CREATE UNIQUE INDEX "oauth_grants_actor_id_client_id_audience_key" ON "oauth_grants" ("actor_id", "client_id", "audience") WHERE ((revoked_at IS NULL) AND (deleted_at IS NULL));
-- Create index "oauth_grants_created_at_id_idx" to table: "oauth_grants"
CREATE INDEX "oauth_grants_created_at_id_idx" ON "oauth_grants" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_grants_updated_at_id_idx" to table: "oauth_grants"
CREATE INDEX "oauth_grants_updated_at_id_idx" ON "oauth_grants" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_grants_client_id_created_at_id_idx" to table: "oauth_grants"
CREATE INDEX "oauth_grants_client_id_created_at_id_idx" ON "oauth_grants" ("client_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_grants_actor_id_created_at_id_idx" to table: "oauth_grants"
CREATE INDEX "oauth_grants_actor_id_created_at_id_idx" ON "oauth_grants" ("actor_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_grants_oauth_client_id_created_at_id_idx" to table: "oauth_grants"
CREATE INDEX "oauth_grants_oauth_client_id_created_at_id_idx" ON "oauth_grants" ("oauth_client_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "sessions" table
CREATE TABLE "sessions" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "kind" text NOT NULL,
  "auth_time" timestamptz NULL,
  "client" text NULL,
  "amr" text NULL,
  "last_used_at" timestamptz NULL,
  "expires_at" timestamptz NULL,
  "user_id" uuid NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "sessions_created_at_id_idx" to table: "sessions"
CREATE INDEX "sessions_created_at_id_idx" ON "sessions" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "sessions_updated_at_id_idx" to table: "sessions"
CREATE INDEX "sessions_updated_at_id_idx" ON "sessions" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "sessions_user_id_created_at_id_idx" to table: "sessions"
CREATE INDEX "sessions_user_id_created_at_id_idx" ON "sessions" ("user_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "login_identities" table
CREATE TABLE "login_identities" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "issuer" text NOT NULL,
  "subject" text NOT NULL,
  "user_id" uuid NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "login_identities_issuer_subject_key" to table: "login_identities"
CREATE UNIQUE INDEX "login_identities_issuer_subject_key" ON "login_identities" ("issuer", "subject") WHERE (deleted_at IS NULL);
-- Create index "login_identities_created_at_id_idx" to table: "login_identities"
CREATE INDEX "login_identities_created_at_id_idx" ON "login_identities" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "login_identities_updated_at_id_idx" to table: "login_identities"
CREATE INDEX "login_identities_updated_at_id_idx" ON "login_identities" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "login_identities_user_id_created_at_id_idx" to table: "login_identities"
CREATE INDEX "login_identities_user_id_created_at_id_idx" ON "login_identities" ("user_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "client_metadata" table
CREATE TABLE "client_metadata" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "url" text NOT NULL,
  "name" text NOT NULL,
  "redirect_uris" jsonb NOT NULL,
  "post_logout_redirect_uris" jsonb NOT NULL,
  "scopes" text NOT NULL,
  "fetched_at" timestamptz NOT NULL,
  "expires_at" timestamptz NOT NULL,
  "stale_until" timestamptz NOT NULL,
  "failed_at" timestamptz NULL,
  "requester" text NULL,
  PRIMARY KEY ("id")
);
-- Create index "client_metadata_url_key" to table: "client_metadata"
CREATE UNIQUE INDEX "client_metadata_url_key" ON "client_metadata" ("url") WHERE (deleted_at IS NULL);
-- Create index "client_metadata_created_at_id_idx" to table: "client_metadata"
CREATE INDEX "client_metadata_created_at_id_idx" ON "client_metadata" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "client_metadata_updated_at_id_idx" to table: "client_metadata"
CREATE INDEX "client_metadata_updated_at_id_idx" ON "client_metadata" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "client_metadata_stale_until_idx" to table: "client_metadata"
CREATE INDEX "client_metadata_stale_until_idx" ON "client_metadata" ("stale_until") WHERE (deleted_at IS NULL);
-- Create index "client_metadata_requester_idx" to table: "client_metadata"
CREATE INDEX "client_metadata_requester_idx" ON "client_metadata" ("requester") WHERE (deleted_at IS NULL);
-- Create "token" table
CREATE TABLE "token" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "version" bigint NOT NULL DEFAULT 1,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "digest" text NOT NULL,
  "kind" text NOT NULL,
  "family" text NOT NULL,
  "scopes" text NOT NULL,
  "audience" text NOT NULL,
  "auth_time" timestamptz NOT NULL,
  "amr" text NOT NULL,
  "expires_at" timestamptz NOT NULL,
  "used_at" timestamptz NULL,
  "principal_kind" text NOT NULL DEFAULT 'person'::text,
  "via" text NULL,
  "client_id" text NULL,
  "redirect_uri" text NULL,
  "code_challenge" text NULL,
  "nonce" text NULL,
  "attempts" bigint NOT NULL DEFAULT 0,
  "actor_id" uuid NOT NULL,
  "session_id" uuid NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "token_digest_check" CHECK (digest ~ '^(?:[0-9a-f]{64})$'::text),
  CONSTRAINT "token_kind_check" CHECK (kind = ANY (ARRAY['access'::text, 'refresh'::text, 'code'::text, 'browser'::text, 'mfa'::text, 'enrol'::text]))
);
-- Create index "token_digest_key" to table: "token"
CREATE UNIQUE INDEX "token_digest_key" ON "token" ("digest");
-- Create index "token_family_key" to table: "token"
CREATE UNIQUE INDEX "token_family_key" ON "token" ("family") WHERE (kind = 'browser'::text);
-- Create index "token_created_at_id_idx" to table: "token"
CREATE INDEX "token_created_at_id_idx" ON "token" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "token_updated_at_id_idx" to table: "token"
CREATE INDEX "token_updated_at_id_idx" ON "token" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "token_family_created_at_id_idx" to table: "token"
CREATE INDEX "token_family_created_at_id_idx" ON "token" ("family", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "token_actor_id_created_at_id_idx" to table: "token"
CREATE INDEX "token_actor_id_created_at_id_idx" ON "token" ("actor_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "token_session_id_created_at_id_idx" to table: "token"
CREATE INDEX "token_session_id_created_at_id_idx" ON "token" ("session_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "token_expires_at_idx" to table: "token"
CREATE INDEX "token_expires_at_idx" ON "token" ("expires_at") WHERE (deleted_at IS NULL);
-- Create "otp" table
CREATE TABLE "otp" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "version" bigint NOT NULL DEFAULT 1,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "id_digest" text NOT NULL,
  "code_digest" text NOT NULL,
  "email" text NOT NULL,
  "purpose" text NOT NULL,
  "attempts" bigint NOT NULL DEFAULT 0,
  "expires_at" timestamptz NOT NULL,
  "used_at" timestamptz NULL,
  "address" text NULL,
  "family" text NULL,
  "signup" boolean NOT NULL DEFAULT false,
  "link_issuer" text NULL,
  "link_subject" text NULL,
  "signup_client" text NULL,
  "user_id" uuid NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "otp_id_digest_check" CHECK (id_digest ~ '^(?:[0-9a-f]{64})$'::text),
  CONSTRAINT "otp_code_digest_check" CHECK (code_digest ~ '^(?:[0-9a-f]{64})$'::text),
  CONSTRAINT "otp_purpose_check" CHECK (purpose = ANY (ARRAY['verify'::text, 'reset'::text, 'change'::text, 'link'::text]))
);
-- Create index "otp_id_digest_key" to table: "otp"
CREATE UNIQUE INDEX "otp_id_digest_key" ON "otp" ("id_digest");
-- Create index "otp_created_at_id_idx" to table: "otp"
CREATE INDEX "otp_created_at_id_idx" ON "otp" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "otp_updated_at_id_idx" to table: "otp"
CREATE INDEX "otp_updated_at_id_idx" ON "otp" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "otp_user_id_created_at_id_idx" to table: "otp"
CREATE INDEX "otp_user_id_created_at_id_idx" ON "otp" ("user_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "mfa" table
CREATE TABLE "mfa" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "version" bigint NOT NULL DEFAULT 1,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "secret" text NOT NULL,
  "last_step" bigint NOT NULL DEFAULT 0,
  "failures" bigint NOT NULL DEFAULT 0,
  "challenge" text NULL,
  "failed_at" timestamptz NULL,
  "locked_until" timestamptz NULL,
  "pending_until" timestamptz NULL,
  "user_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "mfa_challenge_check" CHECK (challenge ~ '^(?:[0-9a-f]{64})$'::text)
);
-- Create index "mfa_user_id_key" to table: "mfa"
CREATE UNIQUE INDEX "mfa_user_id_key" ON "mfa" ("user_id");
-- Create index "mfa_created_at_id_idx" to table: "mfa"
CREATE INDEX "mfa_created_at_id_idx" ON "mfa" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "mfa_updated_at_id_idx" to table: "mfa"
CREATE INDEX "mfa_updated_at_id_idx" ON "mfa" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create "recovery" table
CREATE TABLE "recovery" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "version" bigint NOT NULL DEFAULT 1,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "digest" text NOT NULL,
  "used_at" timestamptz NULL,
  "user_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "recovery_digest_check" CHECK (digest ~ '^(?:[0-9a-f]{64})$'::text)
);
-- Create index "recovery_user_id_digest_key" to table: "recovery"
CREATE UNIQUE INDEX "recovery_user_id_digest_key" ON "recovery" ("user_id", "digest");
-- Create index "recovery_created_at_id_idx" to table: "recovery"
CREATE INDEX "recovery_created_at_id_idx" ON "recovery" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "recovery_updated_at_id_idx" to table: "recovery"
CREATE INDEX "recovery_updated_at_id_idx" ON "recovery" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "recovery_user_id_created_at_id_idx" to table: "recovery"
CREATE INDEX "recovery_user_id_created_at_id_idx" ON "recovery" ("user_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "password" table
CREATE TABLE "password" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "version" bigint NOT NULL DEFAULT 1,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "hash" text NOT NULL,
  "changed_at" timestamptz NOT NULL,
  "user_id" uuid NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "password_user_id_key" to table: "password"
CREATE UNIQUE INDEX "password_user_id_key" ON "password" ("user_id");
-- Create index "password_created_at_id_idx" to table: "password"
CREATE INDEX "password_created_at_id_idx" ON "password" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "password_updated_at_id_idx" to table: "password"
CREATE INDEX "password_updated_at_id_idx" ON "password" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create "attempt" table
CREATE TABLE "attempt" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "version" bigint NOT NULL DEFAULT 1,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "key" text NOT NULL,
  "at" timestamptz NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "attempt_created_at_id_idx" to table: "attempt"
CREATE INDEX "attempt_created_at_id_idx" ON "attempt" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "attempt_updated_at_id_idx" to table: "attempt"
CREATE INDEX "attempt_updated_at_id_idx" ON "attempt" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "attempt_key_at_idx" to table: "attempt"
CREATE INDEX "attempt_key_at_idx" ON "attempt" ("key", "at") WHERE (deleted_at IS NULL);
-- Create "proof_used" table
CREATE TABLE "proof_used" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "version" bigint NOT NULL DEFAULT 1,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "digest" text NOT NULL,
  "expires_at" timestamptz NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "proof_used_digest_check" CHECK (digest ~ '^(?:[0-9a-f]{64})$'::text)
);
-- Create index "proof_used_digest_key" to table: "proof_used"
CREATE UNIQUE INDEX "proof_used_digest_key" ON "proof_used" ("digest");
-- Create index "proof_used_created_at_id_idx" to table: "proof_used"
CREATE INDEX "proof_used_created_at_id_idx" ON "proof_used" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "proof_used_updated_at_id_idx" to table: "proof_used"
CREATE INDEX "proof_used_updated_at_id_idx" ON "proof_used" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "proof_used_expires_at_idx" to table: "proof_used"
CREATE INDEX "proof_used_expires_at_idx" ON "proof_used" ("expires_at") WHERE (deleted_at IS NULL);
-- Create "mails" table
CREATE TABLE "mails" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "purpose" text NOT NULL,
  "ref" text NULL,
  "to" text NOT NULL,
  "locale" text NULL,
  "expires_in" bigint NULL,
  "code" text NULL,
  "state" text NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "mails_created_at_id_idx" to table: "mails"
CREATE INDEX "mails_created_at_id_idx" ON "mails" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "mails_updated_at_id_idx" to table: "mails"
CREATE INDEX "mails_updated_at_id_idx" ON "mails" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "mails_purpose_created_at_id_idx" to table: "mails"
CREATE INDEX "mails_purpose_created_at_id_idx" ON "mails" ("purpose", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "mails_state_created_at_id_idx" to table: "mails"
CREATE INDEX "mails_state_created_at_id_idx" ON "mails" ("state", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "decisions" table
CREATE TABLE "decisions" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "name" text NOT NULL,
  "title" text NULL,
  "description" text NULL,
  "resource" text NULL,
  "active_version_id" uuid NULL,
  PRIMARY KEY ("id")
);
-- Create index "decisions_name_key" to table: "decisions"
CREATE UNIQUE INDEX "decisions_name_key" ON "decisions" ("name") WHERE (deleted_at IS NULL);
-- Create index "decisions_resource_key" to table: "decisions"
CREATE UNIQUE INDEX "decisions_resource_key" ON "decisions" ("resource") WHERE (deleted_at IS NULL);
-- Create index "decisions_created_at_id_idx" to table: "decisions"
CREATE INDEX "decisions_created_at_id_idx" ON "decisions" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "decisions_updated_at_id_idx" to table: "decisions"
CREATE INDEX "decisions_updated_at_id_idx" ON "decisions" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "decisions_active_version_id_created_at_id_idx" to table: "decisions"
CREATE INDEX "decisions_active_version_id_created_at_id_idx" ON "decisions" ("active_version_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "decision_versions" table
CREATE TABLE "decision_versions" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "table" jsonb NOT NULL,
  "reason" text NULL,
  "warnings" jsonb NULL,
  "decision_id" uuid NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "decision_versions_created_at_id_idx" to table: "decision_versions"
CREATE INDEX "decision_versions_created_at_id_idx" ON "decision_versions" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "decision_versions_updated_at_id_idx" to table: "decision_versions"
CREATE INDEX "decision_versions_updated_at_id_idx" ON "decision_versions" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "decision_versions_decision_id_created_at_id_idx" to table: "decision_versions"
CREATE INDEX "decision_versions_decision_id_created_at_id_idx" ON "decision_versions" ("decision_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "flows" table
CREATE TABLE "flows" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "name" text NOT NULL,
  "title" text NULL,
  "description" text NULL,
  "activated_at" timestamptz NULL,
  "schedule_started_at" timestamptz NULL,
  "trigger_type" text NULL,
  "one_run_per_record" boolean NULL,
  "active_version_id" uuid NULL,
  PRIMARY KEY ("id")
);
-- Create index "flows_name_key" to table: "flows"
CREATE UNIQUE INDEX "flows_name_key" ON "flows" ("name") WHERE (deleted_at IS NULL);
-- Create index "flows_created_at_id_idx" to table: "flows"
CREATE INDEX "flows_created_at_id_idx" ON "flows" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flows_updated_at_id_idx" to table: "flows"
CREATE INDEX "flows_updated_at_id_idx" ON "flows" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flows_trigger_type_created_at_id_idx" to table: "flows"
CREATE INDEX "flows_trigger_type_created_at_id_idx" ON "flows" ("trigger_type", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flows_active_version_id_created_at_id_idx" to table: "flows"
CREATE INDEX "flows_active_version_id_created_at_id_idx" ON "flows" ("active_version_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "flow_versions" table
CREATE TABLE "flow_versions" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "definition" jsonb NOT NULL,
  "trigger_type" text NULL,
  "flow_id" uuid NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "flow_versions_created_at_id_idx" to table: "flow_versions"
CREATE INDEX "flow_versions_created_at_id_idx" ON "flow_versions" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_versions_updated_at_id_idx" to table: "flow_versions"
CREATE INDEX "flow_versions_updated_at_id_idx" ON "flow_versions" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_versions_trigger_type_created_at_id_idx" to table: "flow_versions"
CREATE INDEX "flow_versions_trigger_type_created_at_id_idx" ON "flow_versions" ("trigger_type", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_versions_flow_id_created_at_id_idx" to table: "flow_versions"
CREATE INDEX "flow_versions_flow_id_created_at_id_idx" ON "flow_versions" ("flow_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "flow_runs" table
CREATE TABLE "flow_runs" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "input" jsonb NULL,
  "started_by" text NULL,
  "started_via" jsonb NULL,
  "trigger_key" text NULL,
  "record_id" text NULL,
  "one_per_record" boolean NOT NULL,
  "status" text NOT NULL,
  "node" text NULL,
  "why" text NULL,
  "try" bigint NOT NULL,
  "paused_at" timestamptz NULL,
  "planned" boolean NOT NULL,
  "plan" jsonb NULL,
  "undoing" boolean NOT NULL,
  "due_at" timestamptz NULL,
  "settled" jsonb NULL,
  "flow_id" uuid NULL,
  "flow_version_id" uuid NULL,
  PRIMARY KEY ("id")
);
-- Create index "flow_runs_trigger_key_key" to table: "flow_runs"
CREATE UNIQUE INDEX "flow_runs_trigger_key_key" ON "flow_runs" ("trigger_key") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_one_live_key" to table: "flow_runs"
CREATE UNIQUE INDEX "flow_runs_one_live_key" ON "flow_runs" ("flow_id", "record_id") WHERE ((deleted_at IS NULL) AND one_per_record AND (status = ANY (ARRAY['running'::text, 'paused'::text, 'incident'::text, 'compensating'::text])));
-- Create index "flow_runs_record_id_all_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_record_id_all_idx" ON "flow_runs" ("record_id");
-- Create index "flow_runs_input_contains_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_input_contains_idx" ON "flow_runs" USING GIN ("input" jsonb_path_ops);
-- Create index "flow_runs_created_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_created_at_id_idx" ON "flow_runs" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_updated_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_updated_at_id_idx" ON "flow_runs" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_record_id_created_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_record_id_created_at_id_idx" ON "flow_runs" ("record_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_status_created_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_status_created_at_id_idx" ON "flow_runs" ("status", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_due_at_created_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_due_at_created_at_id_idx" ON "flow_runs" ("due_at", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_flow_id_created_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_flow_id_created_at_id_idx" ON "flow_runs" ("flow_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_flow_version_id_created_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_flow_version_id_created_at_id_idx" ON "flow_runs" ("flow_version_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "flow_steps" table
CREATE TABLE "flow_steps" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "node" text NOT NULL,
  "try" bigint NOT NULL,
  "status" text NOT NULL,
  "outcome" jsonb NULL,
  "if_match" text NULL,
  "sends" bigint NULL,
  "sent_at" timestamptz NULL,
  "last_sent_at" timestamptz NULL,
  "settled_by" text NULL,
  "settled_kind" text NULL,
  "settled_via" text NULL,
  "settled_at" timestamptz NULL,
  "flow_run_id" uuid NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "flow_steps_flow_run_id_node_try_key" to table: "flow_steps"
CREATE UNIQUE INDEX "flow_steps_flow_run_id_node_try_key" ON "flow_steps" ("flow_run_id", "node", "try") WHERE (deleted_at IS NULL);
-- Create index "flow_steps_created_at_id_idx" to table: "flow_steps"
CREATE INDEX "flow_steps_created_at_id_idx" ON "flow_steps" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_steps_updated_at_id_idx" to table: "flow_steps"
CREATE INDEX "flow_steps_updated_at_id_idx" ON "flow_steps" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_steps_status_created_at_id_idx" to table: "flow_steps"
CREATE INDEX "flow_steps_status_created_at_id_idx" ON "flow_steps" ("status", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_steps_flow_run_id_created_at_id_idx" to table: "flow_steps"
CREATE INDEX "flow_steps_flow_run_id_created_at_id_idx" ON "flow_steps" ("flow_run_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "flow_waits" table
CREATE TABLE "flow_waits" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "node" text NOT NULL,
  "try" bigint NOT NULL,
  "resource" text NOT NULL,
  "target_id" text NOT NULL,
  "until" jsonb NOT NULL,
  "deadline" timestamptz NOT NULL,
  "deadline_kind" text NOT NULL,
  "status" text NOT NULL,
  "woken_by" text NULL,
  "ended_code" text NULL,
  "flow_run_id" uuid NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "flow_waits_waiting_idx" to table: "flow_waits"
CREATE INDEX "flow_waits_waiting_idx" ON "flow_waits" ("resource", "target_id") WHERE (status = 'waiting'::text);
-- Create index "flow_waits_created_at_id_idx" to table: "flow_waits"
CREATE INDEX "flow_waits_created_at_id_idx" ON "flow_waits" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_waits_updated_at_id_idx" to table: "flow_waits"
CREATE INDEX "flow_waits_updated_at_id_idx" ON "flow_waits" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_waits_target_id_created_at_id_idx" to table: "flow_waits"
CREATE INDEX "flow_waits_target_id_created_at_id_idx" ON "flow_waits" ("target_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_waits_status_created_at_id_idx" to table: "flow_waits"
CREATE INDEX "flow_waits_status_created_at_id_idx" ON "flow_waits" ("status", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_waits_flow_run_id_created_at_id_idx" to table: "flow_waits"
CREATE INDEX "flow_waits_flow_run_id_created_at_id_idx" ON "flow_waits" ("flow_run_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "flow_scans" table
CREATE TABLE "flow_scans" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "scanned_until" timestamptz NULL,
  "scan_reach" timestamptz NULL,
  "flow_version_id" uuid NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "flow_scans_flow_version_id_key" to table: "flow_scans"
CREATE UNIQUE INDEX "flow_scans_flow_version_id_key" ON "flow_scans" ("flow_version_id") WHERE (deleted_at IS NULL);
-- Create index "flow_scans_created_at_id_idx" to table: "flow_scans"
CREATE INDEX "flow_scans_created_at_id_idx" ON "flow_scans" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_scans_updated_at_id_idx" to table: "flow_scans"
CREATE INDEX "flow_scans_updated_at_id_idx" ON "flow_scans" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create "flow_tasks" table
CREATE TABLE "flow_tasks" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "schedule_started_at" timestamptz NOT NULL,
  "due_at" timestamptz NOT NULL,
  "flow_id" uuid NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "flow_tasks_flow_id_schedule_started_at_key" to table: "flow_tasks"
CREATE UNIQUE INDEX "flow_tasks_flow_id_schedule_started_at_key" ON "flow_tasks" ("flow_id", "schedule_started_at") WHERE (deleted_at IS NULL);
-- Create index "flow_tasks_created_at_id_idx" to table: "flow_tasks"
CREATE INDEX "flow_tasks_created_at_id_idx" ON "flow_tasks" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_tasks_updated_at_id_idx" to table: "flow_tasks"
CREATE INDEX "flow_tasks_updated_at_id_idx" ON "flow_tasks" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_tasks_due_at_created_at_id_idx" to table: "flow_tasks"
CREATE INDEX "flow_tasks_due_at_created_at_id_idx" ON "flow_tasks" ("due_at", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_tasks_flow_id_created_at_id_idx" to table: "flow_tasks"
CREATE INDEX "flow_tasks_flow_id_created_at_id_idx" ON "flow_tasks" ("flow_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "approval_requests" table
CREATE TABLE "approval_requests" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "operation" text NOT NULL,
  "resource" text NOT NULL,
  "record_id" text NULL,
  "record_version" bigint NULL,
  "input" jsonb NOT NULL,
  "secrets" text NULL,
  "authors" jsonb NOT NULL,
  "expires_at" timestamptz NOT NULL,
  "status" text NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "approval_requests_record_id_all_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_record_id_all_idx" ON "approval_requests" ("record_id");
-- Create index "approval_requests_input_contains_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_input_contains_idx" ON "approval_requests" USING GIN ("input" jsonb_path_ops);
-- Create index "approval_requests_created_at_id_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_created_at_id_idx" ON "approval_requests" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approval_requests_updated_at_id_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_updated_at_id_idx" ON "approval_requests" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approval_requests_operation_created_at_id_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_operation_created_at_id_idx" ON "approval_requests" ("operation", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approval_requests_resource_created_at_id_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_resource_created_at_id_idx" ON "approval_requests" ("resource", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approval_requests_record_id_created_at_id_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_record_id_created_at_id_idx" ON "approval_requests" ("record_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approval_requests_status_created_at_id_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_status_created_at_id_idx" ON "approval_requests" ("status", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "approvals" table
CREATE TABLE "approvals" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "verdict" text NOT NULL,
  "by_author" boolean NOT NULL,
  "reason" text NULL,
  "approval_request_id" uuid NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "approvals_created_at_id_idx" to table: "approvals"
CREATE INDEX "approvals_created_at_id_idx" ON "approvals" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approvals_updated_at_id_idx" to table: "approvals"
CREATE INDEX "approvals_updated_at_id_idx" ON "approvals" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approvals_approval_request_id_created_at_id_idx" to table: "approvals"
CREATE INDEX "approvals_approval_request_id_created_at_id_idx" ON "approvals" ("approval_request_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "z0_idempotency" table
CREATE TABLE "z0_idempotency" (
  "actor" text NOT NULL,
  "key" text NOT NULL,
  "fingerprint" bytea NOT NULL,
  "value" bytea NOT NULL,
  "created_at" timestamptz NOT NULL,
  PRIMARY KEY ("actor", "key")
);
-- Create index "z0_idempotency_created_at_idx" to table: "z0_idempotency"
CREATE INDEX "z0_idempotency_created_at_idx" ON "z0_idempotency" ("created_at");
-- Create "z0_outbox" table
CREATE TABLE "z0_outbox" (
  "id" uuid NOT NULL,
  "handler" text NOT NULL,
  "resource" text NOT NULL,
  "record_id" uuid NOT NULL,
  "op" text NOT NULL,
  "version" bigint NOT NULL,
  "actor" text NULL,
  "created_at" timestamptz NOT NULL,
  "status" text NOT NULL,
  "attempts" integer NOT NULL,
  "due_at" timestamptz NOT NULL,
  "claimed_by" text NULL,
  "claimed_until" timestamptz NULL,
  "last_error" text NULL,
  "action" text NULL,
  "request_id" text NULL,
  "tags" text[] NULL,
  "internal_by" text NULL,
  "kind" text NULL,
  "via" text NULL,
  "message_id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "revision" bigint NOT NULL DEFAULT 1,
  PRIMARY KEY ("id", "handler")
);
-- Create index "z0_outbox_due_idx" to table: "z0_outbox"
CREATE INDEX "z0_outbox_due_idx" ON "z0_outbox" ("handler", "due_at", "id") WHERE (status = ANY (ARRAY['pending'::text, 'claimed'::text]));
-- Create index "z0_outbox_message_id_key" to table: "z0_outbox"
CREATE UNIQUE INDEX "z0_outbox_message_id_key" ON "z0_outbox" ("message_id");
-- Create "z0_outbox_instances" table
CREATE TABLE "z0_outbox_instances" (
  "id" uuid NOT NULL,
  "handlers" text[] NOT NULL,
  "beat_at" timestamptz NOT NULL,
  PRIMARY KEY ("id")
);
-- Create "z0_owner" table
CREATE TABLE "z0_owner" (
  "id" uuid NOT NULL,
  "owners" text NOT NULL,
  "owners_key" text NOT NULL,
  "at" timestamptz NOT NULL,
  "request_id" text NULL,
  PRIMARY KEY ("id")
);
-- Create index "z0_owner_owners_key" to table: "z0_owner"
CREATE UNIQUE INDEX "z0_owner_owners_key" ON "z0_owner" ("owners_key");
-- Modify "api_keys" table
ALTER TABLE "api_keys" ADD
CONSTRAINT "api_keys_actor_id_fkey" FOREIGN KEY ("actor_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "oauth_clients" table
ALTER TABLE "oauth_clients" ADD
CONSTRAINT "oauth_clients_actor_id_fkey" FOREIGN KEY ("actor_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "oauth_client_secrets" table
ALTER TABLE "oauth_client_secrets" ADD
CONSTRAINT "oauth_client_secrets_oauth_client_id_fkey" FOREIGN KEY ("oauth_client_id") REFERENCES "oauth_clients" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "oauth_grants" table
ALTER TABLE "oauth_grants" ADD
CONSTRAINT "oauth_grants_actor_id_fkey" FOREIGN KEY ("actor_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION, ADD
CONSTRAINT "oauth_grants_oauth_client_id_fkey" FOREIGN KEY ("oauth_client_id") REFERENCES "oauth_clients" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "sessions" table
ALTER TABLE "sessions" ADD
CONSTRAINT "sessions_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "login_identities" table
ALTER TABLE "login_identities" ADD
CONSTRAINT "login_identities_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "token" table
ALTER TABLE "token" ADD
CONSTRAINT "token_actor_id_fkey" FOREIGN KEY ("actor_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION, ADD
CONSTRAINT "token_session_id_fkey" FOREIGN KEY ("session_id") REFERENCES "sessions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "otp" table
ALTER TABLE "otp" ADD
CONSTRAINT "otp_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "mfa" table
ALTER TABLE "mfa" ADD
CONSTRAINT "mfa_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "recovery" table
ALTER TABLE "recovery" ADD
CONSTRAINT "recovery_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "password" table
ALTER TABLE "password" ADD
CONSTRAINT "password_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "decisions" table
ALTER TABLE "decisions" ADD
CONSTRAINT "decisions_active_version_id_fkey" FOREIGN KEY ("active_version_id") REFERENCES "decision_versions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "decision_versions" table
ALTER TABLE "decision_versions" ADD
CONSTRAINT "decision_versions_decision_id_fkey" FOREIGN KEY ("decision_id") REFERENCES "decisions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "flows" table
ALTER TABLE "flows" ADD
CONSTRAINT "flows_active_version_id_fkey" FOREIGN KEY ("active_version_id") REFERENCES "flow_versions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "flow_versions" table
ALTER TABLE "flow_versions" ADD
CONSTRAINT "flow_versions_flow_id_fkey" FOREIGN KEY ("flow_id") REFERENCES "flows" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "flow_runs" table
ALTER TABLE "flow_runs" ADD
CONSTRAINT "flow_runs_flow_id_fkey" FOREIGN KEY ("flow_id") REFERENCES "flows" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION, ADD
CONSTRAINT "flow_runs_flow_version_id_fkey" FOREIGN KEY ("flow_version_id") REFERENCES "flow_versions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "flow_steps" table
ALTER TABLE "flow_steps" ADD
CONSTRAINT "flow_steps_flow_run_id_fkey" FOREIGN KEY ("flow_run_id") REFERENCES "flow_runs" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "flow_waits" table
ALTER TABLE "flow_waits" ADD
CONSTRAINT "flow_waits_flow_run_id_fkey" FOREIGN KEY ("flow_run_id") REFERENCES "flow_runs" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "flow_scans" table
ALTER TABLE "flow_scans" ADD
CONSTRAINT "flow_scans_flow_version_id_fkey" FOREIGN KEY ("flow_version_id") REFERENCES "flow_versions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "flow_tasks" table
ALTER TABLE "flow_tasks" ADD
CONSTRAINT "flow_tasks_flow_id_fkey" FOREIGN KEY ("flow_id") REFERENCES "flows" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Modify "approvals" table
ALTER TABLE "approvals" ADD
CONSTRAINT "approvals_approval_request_id_fkey" FOREIGN KEY ("approval_request_id") REFERENCES "approval_requests" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Create or replace view outbox_messages
CREATE OR REPLACE VIEW outbox_messages AS SELECT
  message_id AS id, revision AS version, created_at, created_at AS updated_at, actor AS created_by, kind AS created_kind, via AS created_via,
  NULL::text AS updated_by, NULL::timestamptz AS deleted_at, NULL::text AS deleted_by,
  handler, resource, record_id::text AS record_id, op, status, attempts::bigint AS attempts, due_at, last_error, action, request_id, id::text AS event_id
FROM z0_outbox;
-- The revision of an outbox row: every update raises it
CREATE OR REPLACE FUNCTION z0_outbox_revision() RETURNS trigger LANGUAGE plpgsql AS
  'BEGIN NEW.revision := OLD.revision + 1; RETURN NEW; END';
-- The trigger of the revision
CREATE OR REPLACE TRIGGER z0_outbox_revision BEFORE UPDATE ON z0_outbox FOR EACH ROW EXECUTE FUNCTION z0_outbox_revision();
-- Z0:sql identity 82b89cec60eeeffca8e980516c31f8224352f89bf270c5c11ccab805bbdb8b9b
-- The one SQL file of the module identity (identity.SQL, z0.Plugin.SQL): the predicates every statement of the module calls, one function
-- each (IdentityPredicates.cut_spellings), and the state rules of its tables, which hold for every writer: the module's raw SQL on its Private
-- tables, the parents' one-statement cascade into them, and the engine (round table 102, B2: Offboard.raise, IdentityPredicates.post_sound,
-- SigningKeys.inv_step). `<app> migrate diff` writes it into the app's migrations after the tables; the start refuses a database whose
-- functions or triggers are not these. Each RAISE has an SQLSTATE of the class Z0 of its own and interpolates no value: core answers it as a
-- refusal of the database and the module reads it by its code (codes.go).
CREATE SCHEMA IF NOT EXISTS identity;

-- can_act: the user is enabled and not deleted.
CREATE OR REPLACE FUNCTION identity.can_act(uid uuid) RETURNS boolean LANGUAGE sql STABLE PARALLEL SAFE AS $$
  SELECT EXISTS (SELECT 1 FROM public.users u WHERE u.id = uid AND u.disabled_at IS NULL AND u.deleted_at IS NULL)
$$;

-- cut: the instant at or below which a row of kind k of the user is dead: 'S' a login row (a token, a browser session, a pending step, an
-- open code), 'K' a key, a grant or a link, 'F' a second factor; any other kind is never live.
CREATE OR REPLACE FUNCTION identity.cut(k text, uid uuid) RETURNS timestamptz LANGUAGE sql STABLE PARALLEL SAFE AS $$
  SELECT CASE WHEN k IN ('S', 'K', 'F') THEN coalesce((SELECT CASE k WHEN 'S' THEN greatest(u.sessions_valid_after, u.factors_reset_at)
                                                                   WHEN 'K' THEN greatest(u.credentials_changed_at, u.factors_reset_at)
                                                                   ELSE u.factors_reset_at END
                                                       FROM public.users u WHERE u.id = uid), '-infinity')
              ELSE 'infinity' END
$$;

-- factor_on: a second factor of the user is on: the one copy, users.mfa_confirmed_at, above the user's cut F.
CREATE OR REPLACE FUNCTION identity.factor_on(uid uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS (SELECT 1 FROM public.users u WHERE u.id = uid AND u.mfa_confirmed_at > identity.cut('F', uid))
$$;

-- session_live: a token row is live: not ended (deleted_at: a revoke, a use, the cut, a cascade, the prune), not expired, a browser session
-- used within the idle limit (seconds; NULL: none), of a user who can act, made above the user's cut S.
-- Law: IdentityPredicates.live_iff
CREATE OR REPLACE FUNCTION identity.session_live(t public.token, idle float8) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT coalesce(t.deleted_at IS NULL AND t.expires_at > now()
    AND (t.kind <> 'browser' OR coalesce(t.used_at, t.created_at) > now() - idle * interval '1 second')
    AND identity.can_act(t.actor_id) AND t.created_at > identity.cut('S', t.actor_id), false)
$$;

-- login_fresh: a live token whose login is at most w seconds old.
CREATE OR REPLACE FUNCTION identity.login_fresh(t public.token, idle float8, w float8) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT identity.session_live(t, idle) AND coalesce(now() <= t.auth_time + w * interval '1 second', false)
$$;

-- session_listed: a session record a list shows: not deleted, not expired, a browser session used within the idle limit.
CREATE OR REPLACE FUNCTION identity.session_listed(s public.sessions, idle float8) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT coalesce(s.deleted_at IS NULL AND s.expires_at > now() AND (s.kind <> 'browser' OR s.last_used_at > now() - idle * interval '1 second'), false)
$$;

-- holds_credential: the user holds a way in: a password, a factor, a live login, a live key or a link above the cut K.
CREATE OR REPLACE FUNCTION identity.holds_credential(uid uuid, idle float8) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS (SELECT 1 FROM public.password p WHERE p.user_id = uid AND p.deleted_at IS NULL)
    OR identity.factor_on(uid)
    OR EXISTS (SELECT 1 FROM public.token t WHERE t.actor_id = uid AND identity.session_live(t, idle))
    OR EXISTS (SELECT 1 FROM public.api_keys k WHERE k.actor_id = uid AND k.deleted_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > now())
                 AND k.created_at > identity.cut('K', uid))
    OR EXISTS (SELECT 1 FROM public.login_identities l WHERE l.user_id = uid AND l.deleted_at IS NULL AND l.created_at > identity.cut('K', uid))
$$;

-- end_credentials: the one end of a user's credentials (a reset, the proof of an address): every token ended, the open codes deleted, and, for
-- a proof, the password, the second factor and its codes.
CREATE OR REPLACE FUNCTION identity.end_credentials(uid uuid, proof boolean) RETURNS void LANGUAGE sql AS $$
  UPDATE public.token SET deleted_at = now(), deleted_by = NULLIF(current_setting('z0.actor', true), '') WHERE actor_id = uid AND deleted_at IS NULL;
  DELETE FROM public.otp WHERE user_id = uid AND used_at IS NULL;
  DELETE FROM public.password WHERE user_id = uid AND proof;
  DELETE FROM public.recovery WHERE user_id = uid AND proof;
  DELETE FROM public.mfa WHERE user_id = uid AND proof;
$$;

-- issued_max: the newest instant a row of the user was issued at (a live token, a code, a key, a link, a factor, a live grant), which a mark
-- is raised above (mark_floor) and a credential change is stamped above.
CREATE OR REPLACE FUNCTION identity.issued_max(uid uuid) RETURNS timestamptz LANGUAGE plpgsql AS $$
DECLARE g timestamptz;
BEGIN
  IF to_regclass('public.oauth_grants') IS NOT NULL THEN
    SELECT max(updated_at) INTO g FROM public.oauth_grants WHERE actor_id = uid AND revoked_at IS NULL AND deleted_at IS NULL;
  END IF;
  RETURN greatest(g,
    (SELECT max(created_at) FROM public.token WHERE actor_id = uid AND deleted_at IS NULL),
    (SELECT max(created_at) FROM public.otp WHERE user_id = uid),
    (SELECT max(created_at) FROM public.api_keys WHERE actor_id = uid AND deleted_at IS NULL),
    (SELECT max(created_at) FROM public.login_identities WHERE user_id = uid AND deleted_at IS NULL),
    (SELECT max(created_at) FROM public.mfa WHERE user_id = uid),
    (SELECT mfa_confirmed_at FROM public.users WHERE id = uid));
END $$;

-- mark_floor: a revocation mark (sessions_valid_after, factors_reset_at) rises above every row issued for the user, by one microsecond, and a
-- factor reset clears mfa_confirmed_at in the same write.
-- Law: Offboard.raise
CREATE OR REPLACE FUNCTION identity.mark_floor() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE f timestamptz;
BEGIN
  f := identity.issued_max(NEW.id) + interval '1 microsecond';
  IF NEW.sessions_valid_after IS DISTINCT FROM OLD.sessions_valid_after THEN
    NEW.sessions_valid_after := greatest(OLD.sessions_valid_after, NEW.sessions_valid_after, f);
  END IF;
  IF NEW.factors_reset_at IS DISTINCT FROM OLD.factors_reset_at THEN
    NEW.factors_reset_at := greatest(OLD.factors_reset_at, NEW.factors_reset_at, f);
    NEW.mfa_confirmed_at := NULL;
  END IF;
  RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER users_marks BEFORE UPDATE OF sessions_valid_after, factors_reset_at ON public.users FOR EACH ROW
  WHEN (OLD.sessions_valid_after IS DISTINCT FROM NEW.sessions_valid_after OR OLD.factors_reset_at IS DISTINCT FROM NEW.factors_reset_at)
  EXECUTE FUNCTION identity.mark_floor();

-- users_cut_tokens: a mark that cuts the logins of a user ends the tokens it cuts, in the transaction of the mark (session_settle then ends
-- their session records).
CREATE OR REPLACE FUNCTION identity.users_cut_tokens() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE public.token SET deleted_at = now(), deleted_by = NULLIF(current_setting('z0.actor', true), '')
    WHERE actor_id = NEW.id AND deleted_at IS NULL AND created_at <= identity.cut('S', NEW.id);
  RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER users_cut_tokens AFTER UPDATE OF sessions_valid_after, factors_reset_at ON public.users FOR EACH ROW
  WHEN (OLD.sessions_valid_after IS DISTINCT FROM NEW.sessions_valid_after OR OLD.factors_reset_at IS DISTINCT FROM NEW.factors_reset_at)
  EXECUTE FUNCTION identity.users_cut_tokens();

-- mfa_summary: the Generated fields of the second factor on the user (recovery_left, mfa_pending_until, mfa_locked_until), from the live
-- factor and codes; mfa_fields calls it after each write of them.
CREATE OR REPLACE FUNCTION identity.mfa_summary(uid uuid) RETURNS void LANGUAGE sql AS $$
  UPDATE public.users u SET recovery_left = v.recovery_left, mfa_pending_until = v.mfa_pending_until, mfa_locked_until = v.mfa_locked_until
  FROM (
    SELECT
      CASE WHEN identity.factor_on(uid) THEN nullif((SELECT count(*) FROM public.recovery r WHERE r.user_id = uid AND r.used_at IS NULL AND r.deleted_at IS NULL), 0) END AS recovery_left,
      CASE WHEN NOT identity.factor_on(uid) AND f.created_at > identity.cut('F', uid) THEN f.pending_until END AS mfa_pending_until,
      CASE WHEN identity.factor_on(uid) THEN f.locked_until END AS mfa_locked_until
    FROM public.users x LEFT JOIN public.mfa f ON f.user_id = x.id AND f.deleted_at IS NULL
    WHERE x.id = uid
  ) v
  WHERE u.id = uid AND (u.recovery_left, u.mfa_pending_until, u.mfa_locked_until) IS DISTINCT FROM (v.recovery_left, v.mfa_pending_until, v.mfa_locked_until)
$$;

CREATE OR REPLACE FUNCTION identity.mfa_fields() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    PERFORM identity.mfa_summary(OLD.user_id);
  ELSIF TG_TABLE_NAME = 'users' THEN
    PERFORM identity.mfa_summary(NEW.id);
  ELSE
    PERFORM identity.mfa_summary(NEW.user_id);
  END IF;
  RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER mfa_fields_rows AFTER INSERT OR DELETE ON public.mfa FOR EACH ROW EXECUTE FUNCTION identity.mfa_fields();

CREATE OR REPLACE TRIGGER mfa_fields_change AFTER UPDATE OF created_at, locked_until, pending_until, deleted_at ON public.mfa FOR EACH ROW
  WHEN (OLD.created_at IS DISTINCT FROM NEW.created_at OR OLD.locked_until IS DISTINCT FROM NEW.locked_until
        OR OLD.pending_until IS DISTINCT FROM NEW.pending_until OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at)
  EXECUTE FUNCTION identity.mfa_fields();

CREATE OR REPLACE TRIGGER recovery_fields_rows AFTER INSERT OR DELETE ON public.recovery FOR EACH ROW EXECUTE FUNCTION identity.mfa_fields();

CREATE OR REPLACE TRIGGER recovery_fields_used AFTER UPDATE OF used_at, deleted_at ON public.recovery FOR EACH ROW
  WHEN (OLD.used_at IS DISTINCT FROM NEW.used_at OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at)
  EXECUTE FUNCTION identity.mfa_fields();

CREATE OR REPLACE TRIGGER users_mfa_fields AFTER UPDATE OF factors_reset_at, mfa_confirmed_at ON public.users FOR EACH ROW
  WHEN (OLD.factors_reset_at IS DISTINCT FROM NEW.factors_reset_at OR OLD.mfa_confirmed_at IS DISTINCT FROM NEW.mfa_confirmed_at)
  EXECUTE FUNCTION identity.mfa_fields();

-- session_made: a session record is made before the tokens of its family (they name it, token.session_id); its last use is its making.
CREATE OR REPLACE FUNCTION identity.session_made() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.last_used_at := now();
  RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER sessions_made BEFORE INSERT ON public.sessions FOR EACH ROW EXECUTE FUNCTION identity.session_made();

-- session_settle: the session record is the fold of its family's live tokens. After each write of a token of a login family (its insert, its
-- end, its use, its expiry), at the commit of the writing transaction (a deferred trigger: a rotation ends its presented row before it inserts the
-- new pair, and the record must not end in between): the record ends when no live token names it, else it takes their latest expiry, the methods
-- of the login that made it (its first token's: a later token of a step-up does not rewrite them) and the last use of a browser session.
-- Law: IdentityPredicates.cascade_is_revoke
CREATE OR REPLACE FUNCTION identity.session_settle() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE e timestamptz;
BEGIN
  PERFORM 1 FROM public.sessions WHERE id = NEW.session_id AND deleted_at IS NULL;
  IF NOT FOUND THEN
    RETURN NULL;
  END IF;
  SELECT max(expires_at) INTO e FROM public.token WHERE session_id = NEW.session_id AND deleted_at IS NULL;
  IF e IS NULL THEN
    UPDATE public.sessions SET deleted_at = now(), updated_at = now(), expires_at = least(expires_at, now()), version = version + 1
      WHERE id = NEW.session_id AND deleted_at IS NULL;
  ELSE
    UPDATE public.sessions s SET expires_at = e, amr = CASE WHEN coalesce(s.amr, '') = '' THEN NEW.amr ELSE s.amr END,
        last_used_at = CASE WHEN NEW.kind = 'browser' THEN coalesce(NEW.used_at, s.last_used_at) ELSE s.last_used_at END
      WHERE s.id = NEW.session_id AND s.deleted_at IS NULL
        AND (s.expires_at IS DISTINCT FROM e OR coalesce(s.amr, '') = '' AND NEW.amr <> ''
             OR NEW.kind = 'browser' AND NEW.used_at IS NOT NULL AND s.last_used_at IS DISTINCT FROM NEW.used_at);
  END IF;
  RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS token_session_settle ON public.token; -- a constraint trigger has no OR REPLACE

CREATE CONSTRAINT TRIGGER token_session_settle AFTER INSERT OR UPDATE OF deleted_at, expires_at, used_at ON public.token
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.session_id IS NOT NULL) EXECUTE FUNCTION identity.session_settle();

-- key_minter_check: a key's scopes and audience are within its minter's live access token at the mint, and an activate needs that token live;
-- a mint or an activate at or below the user's cut K is refused. The minting token is a value of the key, read here once, never an edge: no
-- record can make a revoke refusable (IdentityPredicates, Go-must 9).
CREATE OR REPLACE FUNCTION identity.key_minter_check() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.minted_by_token <> '' THEN
    IF TG_OP = 'INSERT' THEN
      PERFORM 1 FROM public.token t JOIN public.users u ON u.id = t.actor_id
        WHERE t.id = NEW.minted_by_token::uuid AND t.kind = 'access' AND t.client_id IS NULL AND t.actor_id = NEW.actor_id
          AND t.deleted_at IS NULL AND t.expires_at > clock_timestamp() AND identity.can_act(u.id)
          AND string_to_array(NEW.scopes, ' ') <@ string_to_array(t.scopes, ' ') AND NOT 'identity:keys' = ANY (string_to_array(NEW.scopes, ' '))
          AND string_to_array(NEW.audience, ' ') <@ string_to_array(t.audience, ' ')
        FOR SHARE OF t, u;
    ELSE
      PERFORM 1 FROM public.token t JOIN public.users u ON u.id = t.actor_id
        WHERE t.id = NEW.minted_by_token::uuid AND t.kind = 'access' AND t.client_id IS NULL
          AND t.deleted_at IS NULL AND t.expires_at > clock_timestamp() AND identity.can_act(u.id)
        FOR SHARE OF t, u;
    END IF;
    IF NOT FOUND THEN
      RAISE EXCEPTION 'identity: the minter''s token is no longer valid' USING ERRCODE = 'Z0I01';
    END IF;
    PERFORM 1 FROM public.users k WHERE k.id = NEW.actor_id
      AND CASE WHEN TG_OP = 'INSERT' THEN NEW.created_at ELSE NEW.updated_at END > identity.cut('K', k.id);
    IF NOT FOUND THEN
      RAISE EXCEPTION 'identity: the key is at or below the cut of its user' USING ERRCODE = 'Z0I02';
    END IF;
  END IF;
  NEW.minted_by_token := '';
  RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER api_keys_minter_check BEFORE INSERT ON public.api_keys FOR EACH ROW EXECUTE FUNCTION identity.key_minter_check();

CREATE OR REPLACE TRIGGER api_keys_activator_check BEFORE UPDATE ON public.api_keys FOR EACH ROW
  WHEN (OLD.status = 'pending' AND NEW.status = 'active') EXECUTE FUNCTION identity.key_minter_check();
