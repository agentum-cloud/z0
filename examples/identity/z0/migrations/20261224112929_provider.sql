-- The provider's tables (identity.Config.Issuer). The two indexes of "token" are made without CONCURRENTLY, so that the file runs as one transaction: right
-- for the example's small table. In an app with people signed in keep what `migrate diff` writes.

-- Create "auth_request" table
CREATE TABLE "auth_request" (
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
  "client_id" text NOT NULL,
  "redirect_uri" text NOT NULL,
  "scopes" text NOT NULL,
  "audience" text NOT NULL,
  "code_challenge" text NULL,
  "state" text NULL,
  "nonce" text NULL,
  "expires_at" timestamptz NOT NULL,
  "consumed_at" timestamptz NULL,
  "prompt_none" boolean NOT NULL DEFAULT false,
  "reconsent" boolean NOT NULL DEFAULT false,
  "not_before" timestamptz NULL,
  "max_age" bigint NULL,
  "hint_sub" text NULL,
  "acr_mfa" boolean NOT NULL DEFAULT false,
  "acr_unknown" boolean NOT NULL DEFAULT false,
  "request_error" text NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "auth_request_digest_check" CHECK (digest ~ '^(?:[0-9a-f]{64})$'::text)
);
-- Create index "auth_request_digest_key" to table: "auth_request"
CREATE UNIQUE INDEX "auth_request_digest_key" ON "auth_request" ("digest");
-- Create index "auth_request_created_at_id_idx" to table: "auth_request"
CREATE INDEX "auth_request_created_at_id_idx" ON "auth_request" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "auth_request_updated_at_id_idx" to table: "auth_request"
CREATE INDEX "auth_request_updated_at_id_idx" ON "auth_request" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "auth_request_expires_at_idx" to table: "auth_request"
CREATE INDEX "auth_request_expires_at_idx" ON "auth_request" ("expires_at") WHERE (deleted_at IS NULL);
-- Create "registration" table
CREATE TABLE "registration" (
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
  "client_id" text NOT NULL,
  "requester" text NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "registration_client_id_key" to table: "registration"
CREATE UNIQUE INDEX "registration_client_id_key" ON "registration" ("client_id");
-- Create index "registration_created_at_id_idx" to table: "registration"
CREATE INDEX "registration_created_at_id_idx" ON "registration" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "registration_updated_at_id_idx" to table: "registration"
CREATE INDEX "registration_updated_at_id_idx" ON "registration" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "registration_requester_idx" to table: "registration"
CREATE INDEX "registration_requester_idx" ON "registration" ("requester") WHERE (deleted_at IS NULL);
-- Create "signing_horizon" table
CREATE TABLE "signing_horizon" (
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
  "singleton" text NOT NULL,
  "max_age_ms" bigint NOT NULL,
  "horizon" timestamptz NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "signing_horizon_singleton_check" CHECK (singleton = ANY (ARRAY['one'::text]))
);
-- Create index "signing_horizon_singleton_key" to table: "signing_horizon"
CREATE UNIQUE INDEX "signing_horizon_singleton_key" ON "signing_horizon" ("singleton");
-- Create index "signing_horizon_created_at_id_idx" to table: "signing_horizon"
CREATE INDEX "signing_horizon_created_at_id_idx" ON "signing_horizon" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "signing_horizon_updated_at_id_idx" to table: "signing_horizon"
CREATE INDEX "signing_horizon_updated_at_id_idx" ON "signing_horizon" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Modify "token" table
ALTER TABLE "token" ADD COLUMN "grant_id" uuid NULL, ADD COLUMN "oauth_client_id" uuid NULL, ADD
CONSTRAINT "token_grant_id_fkey" FOREIGN KEY ("grant_id") REFERENCES "oauth_grants" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION, ADD
CONSTRAINT "token_oauth_client_id_fkey" FOREIGN KEY ("oauth_client_id") REFERENCES "oauth_clients" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Create index "token_grant_id_created_at_id_idx" to table: "token"
CREATE INDEX "token_grant_id_created_at_id_idx" ON "token" ("grant_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "token_oauth_client_id_created_at_id_idx" to table: "token"
CREATE INDEX "token_oauth_client_id_created_at_id_idx" ON "token" ("oauth_client_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Z0:sql identity d0fe4e2622dee8a69ba29d6d8710e07901c8d3d88810a12e7a33a517ebda9ff4
-- The one SQL file of the module identity (identity.SQL, z0.Plugin.SQL): the predicates every statement of the module calls, one function
-- each (IdentityPredicates.cut_spellings), and the state rules of its tables, which hold for every writer: the module's raw SQL on its Private
-- tables, the parents' one-statement cascade into them, and the engine (Offboard.raise, IdentityPredicates.post_sound,
-- SigningKeys.inv_step). `<app> migrate diff` writes it into the app's migrations after the tables; the start refuses a database whose
-- functions or triggers are not these. Each RAISE has an SQLSTATE of the class Z0 of its own and interpolates no value: core answers it as a
-- refusal of the database and the module reads it by its code (codes.go).
CREATE SCHEMA IF NOT EXISTS identity;

-- can_act: the user is enabled and not deleted.
CREATE OR REPLACE FUNCTION identity.can_act(uid uuid) RETURNS boolean LANGUAGE sql STABLE PARALLEL SAFE AS $$
  SELECT EXISTS (SELECT 1 FROM public.users u WHERE u.id = uid AND u.disabled_at IS NULL AND u.deleted_at IS NULL)
$$;

-- can_login: the user can act and is a person (users.person, set at the create and never changed): every statement that issues or extends a
-- person's login (a password, a code, a session, a family and its refresh, a passkey, a factor, a link, an invitation's accept) reads it in its
-- own transaction; a client's own sign-in (client_credentials) reads can_act. A non-person never holds a person's login, whatever it held before.
-- Law: Accounts.login_subject_person, Accounts.creds_all_persons, Accounts.machine_answers_as_unknown
CREATE OR REPLACE FUNCTION identity.can_login(uid uuid) RETURNS boolean LANGUAGE sql STABLE PARALLEL SAFE AS $$
  SELECT EXISTS (SELECT 1 FROM public.users u WHERE u.id = uid AND u.person AND u.disabled_at IS NULL AND u.deleted_at IS NULL)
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

-- factor_on: a second factor of the user is on: the one copy, users.mfa_confirmed_at (the rollup factor_copy keeps), above the user's cut F.
CREATE OR REPLACE FUNCTION identity.factor_on(uid uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS (SELECT 1 FROM public.users u WHERE u.id = uid AND u.mfa_confirmed_at > identity.cut('F', uid))
$$;

-- totp_on: the user's TOTP authenticator is on: confirmed above the user's cut F.
CREATE OR REPLACE FUNCTION identity.totp_on(uid uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS (SELECT 1 FROM public.mfa f WHERE f.user_id = uid AND f.deleted_at IS NULL AND f.confirmed_at > identity.cut('F', uid))
$$;

-- factor_copy: the newest confirmation of the user's live factors, the TOTP confirmed above the cut F and every passkey not deleted made above the
-- cut K; NULL for none: what users.mfa_confirmed_at holds (mfa_summary writes it after each write of a factor or a mark).
-- Law: IdentityPredicates.factor_on_set
CREATE OR REPLACE FUNCTION identity.factor_copy(uid uuid) RETURNS timestamptz LANGUAGE sql STABLE AS $$
  SELECT greatest(
    (SELECT max(f.confirmed_at) FROM public.mfa f WHERE f.user_id = uid AND f.deleted_at IS NULL AND f.confirmed_at > identity.cut('F', uid)),
    (SELECT max(p.created_at) FROM public.passkeys p WHERE p.user_id = uid AND p.deleted_at IS NULL AND p.created_at > identity.cut('K', uid)))
$$;

-- session_live: a token row is live: not ended (deleted_at: a revoke, a use, the cut, a cascade, the prune), not expired, a browser session
-- used within the idle limit (seconds; NULL: none), made above the user's cut S, of a user who can log in for a person's row (a login's, no
-- client; or a client's through a grant) and who can act for a client's own (client credentials: a client and no grant). grant_id is the
-- provider's column, read through to_jsonb: the token of an app without the provider has neither it nor a client.
-- Law: IdentityPredicates.live_iff, Accounts.login_subject_person
CREATE OR REPLACE FUNCTION identity.session_live(t public.token, idle float8) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT coalesce(t.deleted_at IS NULL AND t.expires_at > now()
    AND (t.kind <> 'browser' OR coalesce(t.used_at, t.created_at) > now() - idle * interval '1 second')
    AND CASE WHEN t.client_id IS NULL OR to_jsonb(t) ->> 'grant_id' IS NOT NULL THEN identity.can_login(t.actor_id) ELSE identity.can_act(t.actor_id) END
    AND t.created_at > identity.cut('S', t.actor_id), false)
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

-- signs_in: the user has a way to sign in: a password, a live passkey or a live link above the cut K (the TOTP is a second factor only; a live
-- login is no way in again, which is why a delete reads this and not holds_credential).
CREATE OR REPLACE FUNCTION identity.signs_in(uid uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS (SELECT 1 FROM public.password p WHERE p.user_id = uid AND p.deleted_at IS NULL)
    OR EXISTS (SELECT 1 FROM public.passkeys k WHERE k.user_id = uid AND k.deleted_at IS NULL AND k.created_at > identity.cut('K', uid))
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

-- issued_max: the newest instant a row of the user was issued at (a live token, a code, a key, a link, a factor and its confirmation, a live
-- passkey, a live grant), which a mark is raised above (mark_floor) and a credential change is stamped above.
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
    (SELECT max(greatest(created_at, confirmed_at)) FROM public.mfa WHERE user_id = uid),
    (SELECT max(created_at) FROM public.passkeys WHERE user_id = uid AND deleted_at IS NULL),
    (SELECT mfa_confirmed_at FROM public.users WHERE id = uid));
END $$;

-- mark_floor: a revocation mark (sessions_valid_after, factors_reset_at) rises above every row issued for the user, by one microsecond. A
-- factor reset leaves every factor below its cut, and mfa_summary writes the copy of the factor set again after it (users_mfa_fields).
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

-- mfa_summary: the Generated fields of the second factor on the user from the live factors and codes: mfa_confirmed_at, the one copy of the
-- factor set (factor_copy: the TOTP and the passkeys), and the TOTP's recovery_codes_left, authenticator_confirm_until and authenticator_locked_until; mfa_fields calls it
-- after each write of a factor, a code or a mark of the user. No statement writes the copy by hand.
-- Law: IdentityPredicates.factor_on_set
CREATE OR REPLACE FUNCTION identity.mfa_summary(uid uuid) RETURNS void LANGUAGE sql AS $$
  UPDATE public.users u SET mfa_confirmed_at = v.mfa_confirmed_at, recovery_codes_left = v.recovery_codes_left, authenticator_confirm_until = v.authenticator_confirm_until,
      authenticator_locked_until = v.authenticator_locked_until
  FROM (
    SELECT
      identity.factor_copy(uid) AS mfa_confirmed_at,
      CASE WHEN identity.totp_on(uid) THEN nullif((SELECT count(*) FROM public.recovery r WHERE r.user_id = uid AND r.used_at IS NULL AND r.deleted_at IS NULL), 0) END AS recovery_codes_left,
      CASE WHEN NOT identity.totp_on(uid) AND f.created_at > identity.cut('F', uid) THEN f.pending_until END AS authenticator_confirm_until,
      CASE WHEN identity.totp_on(uid) THEN f.locked_until END AS authenticator_locked_until
    FROM public.users x LEFT JOIN public.mfa f ON f.user_id = x.id AND f.deleted_at IS NULL
    WHERE x.id = uid
  ) v
  WHERE u.id = uid AND (u.mfa_confirmed_at, u.recovery_codes_left, u.authenticator_confirm_until, u.authenticator_locked_until)
    IS DISTINCT FROM (v.mfa_confirmed_at, v.recovery_codes_left, v.authenticator_confirm_until, v.authenticator_locked_until)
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

CREATE OR REPLACE TRIGGER mfa_fields_change AFTER UPDATE OF created_at, locked_until, pending_until, deleted_at, confirmed_at ON public.mfa FOR EACH ROW
  WHEN (OLD.created_at IS DISTINCT FROM NEW.created_at OR OLD.locked_until IS DISTINCT FROM NEW.locked_until
        OR OLD.pending_until IS DISTINCT FROM NEW.pending_until OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at
        OR OLD.confirmed_at IS DISTINCT FROM NEW.confirmed_at)
  EXECUTE FUNCTION identity.mfa_fields();

CREATE OR REPLACE TRIGGER passkeys_fields_rows AFTER INSERT OR DELETE ON public.passkeys FOR EACH ROW EXECUTE FUNCTION identity.mfa_fields();

CREATE OR REPLACE TRIGGER passkeys_fields_change AFTER UPDATE OF created_at, deleted_at ON public.passkeys FOR EACH ROW
  WHEN (OLD.created_at IS DISTINCT FROM NEW.created_at OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at)
  EXECUTE FUNCTION identity.mfa_fields();

CREATE OR REPLACE TRIGGER recovery_fields_rows AFTER INSERT OR DELETE ON public.recovery FOR EACH ROW EXECUTE FUNCTION identity.mfa_fields();

CREATE OR REPLACE TRIGGER recovery_fields_used AFTER UPDATE OF used_at, deleted_at ON public.recovery FOR EACH ROW
  WHEN (OLD.used_at IS DISTINCT FROM NEW.used_at OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at)
  EXECUTE FUNCTION identity.mfa_fields();

CREATE OR REPLACE TRIGGER users_mfa_fields AFTER UPDATE OF factors_reset_at, credentials_changed_at ON public.users FOR EACH ROW
  WHEN (OLD.factors_reset_at IS DISTINCT FROM NEW.factors_reset_at OR OLD.credentials_changed_at IS DISTINCT FROM NEW.credentials_changed_at)
  EXECUTE FUNCTION identity.mfa_fields();

-- passkey_keeps_signin: the delete of a live passkey (made above its user's cut K) of a user who can act never leaves that user without a way to
-- sign in (signs_in, read after the delete in its own transaction): a write of credentials may not lock a user out. A passkey a
-- cut has already ended (a factor reset, a password change or reset, the proof of an address: each deletes the passkeys it ended) and a passkey
-- of a user who is gone are no way in, and their delete is not asked.
-- Law: Passkey.last_signin_kept
CREATE OR REPLACE FUNCTION identity.passkey_keeps_signin() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.created_at > identity.cut('K', NEW.user_id) AND identity.can_act(NEW.user_id) AND NOT identity.signs_in(NEW.user_id) THEN
    RAISE EXCEPTION 'identity: a passkey that is the last way to sign in is not deleted' USING ERRCODE = 'Z0I03';
  END IF;
  RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER passkeys_keep_signin AFTER UPDATE OF deleted_at ON public.passkeys FOR EACH ROW
  WHEN (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL) EXECUTE FUNCTION identity.passkey_keeps_signin();

-- last_owner: the disable, the delete, the change of kind (a person made a non-person) and the erase of a user of the owner set in force (z0_owner.ids, the ids the newest declaration resolved,
-- never its addresses again) when no other member is a live, enabled person (can_login; a key that names no user never counts), whatever the
-- rows said and whoever writes (a route, a /batch, a flow, a Hook's write, a z0.Do, a cascade, an app's Hook that does not call the module's):
-- core's SQLSTATE of the last owner, Z0O01, the 409 last_owner. The rows judged the write before its statement, so their 403 and 404 come first.
-- It reads z0_owner and the members' rows in the write's own transaction, at that transaction's level (the engine's SERIALIZABLE): z0_owner has
-- no index on at, so the read scans it, and a declaration that commits after the read is a phantom of it (Accounts.handover_disable_race), a
-- disable of the other owner a write skew (Accounts.snapshot_disables_strand): one of the two aborts and runs again. An enable, and a write
-- of a user who is no live person already (a disabled owner's delete, a deleted owner's erase by core's retention), are never refused: they
-- strand nobody. A statement that writes several owners sees, for each row, the rows it wrote before it.
-- Law: Accounts.last_live_owner, Accounts.kept_owner_never_counts, Accounts.snapshot_disables_strand, Accounts.handover_disable_race
CREATE OR REPLACE FUNCTION identity.last_owner() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE ids jsonb;
BEGIN
  SELECT o.ids::jsonb INTO ids FROM public.z0_owner o ORDER BY o."at" DESC, o.id DESC LIMIT 1;
  IF ids ? OLD.id::text AND identity.can_login(OLD.id) AND NOT EXISTS (
       SELECT 1 FROM jsonb_array_elements_text(ids) i(id)
         JOIN public.users u ON u.id = CASE WHEN i.id ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN i.id::uuid END
       WHERE u.id <> OLD.id AND identity.can_login(u.id)) THEN
    RAISE EXCEPTION 'identity: the last live owner is not disabled or deleted' USING ERRCODE = 'Z0O01';
  END IF;
  IF TG_OP = 'DELETE' THEN
    RETURN OLD;
  END IF;
  RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER users_last_owner BEFORE UPDATE OF disabled_at, deleted_at, person ON public.users FOR EACH ROW
  WHEN (OLD.disabled_at IS NULL AND NEW.disabled_at IS NOT NULL OR OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL OR OLD.person AND NOT NEW.person)
  EXECUTE FUNCTION identity.last_owner();

CREATE OR REPLACE TRIGGER users_last_owner_erase BEFORE DELETE ON public.users FOR EACH ROW EXECUTE FUNCTION identity.last_owner();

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

-- The provider's rules: an app without the provider (no SigningKey) has none of what follows (identity.SQL cuts the file here).

-- signing_key_life: a signing key row is never deleted, goes next, active, retired and never back, never changes its id, algorithm, public key
-- or not_before, keeps its published_until once set, and a next key becomes active only once it was published for the JWKS max-age (the horizon).
-- Law: SigningKeys.inv_step
CREATE OR REPLACE FUNCTION identity.signing_key_life() RETURNS trigger LANGUAGE plpgsql AS $$
  DECLARE
    ms bigint;
    h timestamptz;
  BEGIN
    IF TG_OP = 'DELETE' THEN
      RAISE EXCEPTION 'signing_keys: a key row is kept, never deleted' USING ERRCODE = 'Z0S01';
    END IF;
    IF NEW.deleted_at IS NOT NULL AND (TG_OP = 'INSERT' OR NEW.deleted_at IS DISTINCT FROM OLD.deleted_at) THEN
      RAISE EXCEPTION 'signing_keys: a key row is kept, never deleted (nor soft-deleted)' USING ERRCODE = 'Z0S02';
    END IF;
    IF NEW.alg NOT IN ('RS256', 'ES256') OR NEW.status NOT IN ('next', 'active', 'retired') OR (NEW.status = 'retired') <> (NEW.published_until IS NOT NULL) THEN
      RAISE EXCEPTION 'signing_keys: an algorithm RS256 or ES256, a status next, active or retired, and a published_until for a retired key only' USING ERRCODE = 'Z0S03';
    END IF;
    IF TG_OP = 'INSERT' THEN
      IF NEW.status = 'next' THEN
        SELECT s.max_age_ms, s.horizon INTO ms, h FROM public.signing_horizon s;
        IF FOUND THEN
          NEW.not_before := greatest(clock_timestamp() + ms * interval '1 millisecond', h);
        ELSE
          NEW.not_before := greatest(NEW.not_before, clock_timestamp());
        END IF;
      ELSE
        NEW.not_before := clock_timestamp();
      END IF;
      RETURN NEW;
    END IF;
    IF NEW.kid IS DISTINCT FROM OLD.kid OR NEW.alg IS DISTINCT FROM OLD.alg OR NEW.public_jwk IS DISTINCT FROM OLD.public_jwk
       OR NEW.not_before IS DISTINCT FROM OLD.not_before THEN
      RAISE EXCEPTION 'signing_keys: a key never changes its id, algorithm, public key or not_before' USING ERRCODE = 'Z0S04';
    END IF;
    IF OLD.published_until IS NOT NULL AND NEW.published_until IS DISTINCT FROM OLD.published_until THEN
      RAISE EXCEPTION 'signing_keys: a published_until, once set, never changes' USING ERRCODE = 'Z0S05';
    END IF;
    IF (OLD.status, NEW.status) NOT IN (('next', 'next'), ('next', 'active'), ('active', 'active'), ('active', 'retired'), ('retired', 'retired')) THEN
      RAISE EXCEPTION 'signing_keys: a key goes next, active, retired and never back' USING ERRCODE = 'Z0S06';
    END IF;
    IF OLD.status = 'next' AND NEW.status = 'active'
       AND greatest(NEW.not_before, (SELECT s.horizon FROM public.signing_horizon s)) > now() THEN
      RAISE EXCEPTION 'identity: the next key has not been published long enough: clients may not have fetched it yet' USING ERRCODE = 'Z0S07';
    END IF;
    RETURN NEW;
  END $$;

CREATE OR REPLACE TRIGGER signing_key_life BEFORE INSERT OR UPDATE ON public.signing_keys FOR EACH ROW EXECUTE FUNCTION identity.signing_key_life();

CREATE OR REPLACE TRIGGER signing_key_kept BEFORE DELETE ON public.signing_keys FOR EACH ROW EXECUTE FUNCTION identity.signing_key_life();

-- grant_revoked: a deleted grant is a withdrawn one (revoked_at), whoever deletes it: the Hook refuses its restore, and a consent of the same client
-- and resource is a new grant. Its tokens end by the cascade of the edge token.grant in the delete's own statement (IdentityWrites
-- .grant_cascade_refines_unconsent), not here.
CREATE OR REPLACE FUNCTION identity.grant_revoked() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.revoked_at := coalesce(NEW.revoked_at, now());
  RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER oauth_grants_revoked BEFORE UPDATE OF deleted_at ON public.oauth_grants FOR EACH ROW
  WHEN (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL) EXECUTE FUNCTION identity.grant_revoked();

-- session_ended: the end of a session record (deleted_at from NULL to set, whoever writes it: core's delete, the prune, session_settle and every
-- write it follows, the cascade of the user's delete) leaves, in the ending transaction, one delivery row of OpenID Connect Back-Channel Logout for
-- each client of the record's client_ids that has a backchannel_logout_uri then (not empty: '' is none, as NULL is): for the handler identity, the action backchannel_logout, the
-- session as record_id and only the client and the user as tags (the delivery reads the address again and signs the logout token then). A plain
-- INSERT: nothing of z0_outbox is read, so no SERIALIZABLE end takes a predicate lock on it; the edge in WHEN writes a record's rows once.
-- Law: Logout.logout_once_per_end
CREATE OR REPLACE FUNCTION identity.session_ended() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO public.z0_outbox (id, handler, resource, record_id, op, version, actor, created_at, status, attempts, due_at, action, tags)
    SELECT gen_random_uuid(), 'identity', 'session', NEW.id, 'delete', NEW.version, NULLIF(current_setting('z0.actor', true), ''), now(), 'pending', 0, now(),
      'backchannel_logout', ARRAY[c, NEW.user_id::text]
    FROM unnest(string_to_array(NEW.client_ids, ' ')) AS c
    WHERE EXISTS (SELECT 1 FROM public.oauth_clients o WHERE o.client_id = c AND o.deleted_at IS NULL AND o.backchannel_logout_uri <> '')
       OR EXISTS (SELECT 1 FROM public.client_metadata d WHERE d.url = c AND d.deleted_at IS NULL AND d.backchannel_logout_uri <> '');
  RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER sessions_ended AFTER UPDATE OF deleted_at ON public.sessions FOR EACH ROW
  WHEN (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL) EXECUTE FUNCTION identity.session_ended();

-- session_kept: a session record leaves the table only once it has ended: its end is what tells its clients (session_ended), so a record that has
-- not ended is never removed with no delivery row (core's erase and a purge take ended records only).
-- Law: Logout.logout_once_per_end
CREATE OR REPLACE FUNCTION identity.session_kept() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'identity: a session record that has not ended is not removed' USING ERRCODE = 'Z0I04';
END $$;

CREATE OR REPLACE TRIGGER sessions_kept BEFORE DELETE ON public.sessions FOR EACH ROW WHEN (OLD.deleted_at IS NULL) EXECUTE FUNCTION identity.session_kept();

-- client_marks: the mark of a client whose metadata document changed (or did not match its address): a grant of the client last written (created or
-- widened: updated_at) at or before consents_after is dead for every reader (grantStale), and the pass that ends such grants, one transaction per
-- chunk, picks them. The document's first transaction raises it and nothing lowers it; the hourly prune deletes it once it is past and no grant of
-- the client that is not ended stands at or below it (deadMarks: it judges no grant). It lives here, never on a client_metadata row, which a drop, an
-- eviction or core's retention removes while a grant under it is live, and a lost mark would read as none.
-- Law: ClientMark.marked_needs_new_consent
CREATE TABLE IF NOT EXISTS identity.client_marks (client_id text PRIMARY KEY, consents_after timestamptz NOT NULL);

-- client_mark: the mark of the client c, '-infinity' for none (the shape of cut).
CREATE OR REPLACE FUNCTION identity.client_mark(c text) RETURNS timestamptz LANGUAGE sql STABLE PARALLEL SAFE AS $$
  SELECT coalesce((SELECT m.consents_after FROM identity.client_marks m WHERE m.client_id = c), '-infinity')
$$;
