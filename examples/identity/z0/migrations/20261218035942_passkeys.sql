-- Modify "mfa" table
ALTER TABLE "mfa" ADD COLUMN "confirmed_at" timestamptz NULL;
-- Create "passkey_challenge" table
CREATE TABLE "passkey_challenge" (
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
  "purpose" text NOT NULL,
  "bound" text NOT NULL,
  "session" text NOT NULL,
  "rp_id" text NOT NULL,
  "expires_at" timestamptz NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "passkey_challenge_digest_check" CHECK (digest ~ '^(?:[0-9a-f]{64})$'::text),
  CONSTRAINT "passkey_challenge_purpose_check" CHECK (purpose = ANY (ARRAY['reg'::text, 'auth'::text]))
);
-- Create index "passkey_challenge_digest_key" to table: "passkey_challenge"
CREATE UNIQUE INDEX "passkey_challenge_digest_key" ON "passkey_challenge" ("digest");
-- Create index "passkey_challenge_created_at_id_idx" to table: "passkey_challenge"
CREATE INDEX "passkey_challenge_created_at_id_idx" ON "passkey_challenge" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "passkey_challenge_updated_at_id_idx" to table: "passkey_challenge"
CREATE INDEX "passkey_challenge_updated_at_id_idx" ON "passkey_challenge" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "passkey_challenge_expires_at_idx" to table: "passkey_challenge"
CREATE INDEX "passkey_challenge_expires_at_idx" ON "passkey_challenge" ("expires_at") WHERE (deleted_at IS NULL);
-- Create "passkeys" table
CREATE TABLE "passkeys" (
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
  "aaguid" text NULL,
  "transports" text NULL,
  "backup_state" boolean NULL,
  "last_used_at" timestamptz NULL,
  "user_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "passkeys_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);
-- Create index "passkeys_created_at_id_idx" to table: "passkeys"
CREATE INDEX "passkeys_created_at_id_idx" ON "passkeys" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "passkeys_updated_at_id_idx" to table: "passkeys"
CREATE INDEX "passkeys_updated_at_id_idx" ON "passkeys" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "passkeys_user_id_created_at_id_idx" to table: "passkeys"
CREATE INDEX "passkeys_user_id_created_at_id_idx" ON "passkeys" ("user_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "passkey_credential" table
CREATE TABLE "passkey_credential" (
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
  "credential_digest" text NOT NULL,
  "credential_id" text NOT NULL,
  "public_key" text NOT NULL,
  "alg" bigint NOT NULL,
  "sign_count" bigint NOT NULL DEFAULT 0,
  "backup_eligible" boolean NOT NULL,
  "uv_initialized" boolean NOT NULL,
  "passkey_id" uuid NOT NULL,
  "user_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "passkey_credential_passkey_id_fkey" FOREIGN KEY ("passkey_id") REFERENCES "passkeys" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION,
  CONSTRAINT "passkey_credential_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION,
  CONSTRAINT "passkey_credential_credential_digest_check" CHECK (credential_digest ~ '^(?:[0-9a-f]{64})$'::text)
);
-- Create index "passkey_credential_credential_digest_key" to table: "passkey_credential"
CREATE UNIQUE INDEX "passkey_credential_credential_digest_key" ON "passkey_credential" ("credential_digest");
-- Create index "passkey_credential_passkey_id_key" to table: "passkey_credential"
CREATE UNIQUE INDEX "passkey_credential_passkey_id_key" ON "passkey_credential" ("passkey_id");
-- Create index "passkey_credential_created_at_id_idx" to table: "passkey_credential"
CREATE INDEX "passkey_credential_created_at_id_idx" ON "passkey_credential" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "passkey_credential_updated_at_id_idx" to table: "passkey_credential"
CREATE INDEX "passkey_credential_updated_at_id_idx" ON "passkey_credential" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "passkey_credential_user_id_created_at_id_idx" to table: "passkey_credential"
CREATE INDEX "passkey_credential_user_id_created_at_id_idx" ON "passkey_credential" ("user_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Z0:sql identity 105fd2062c80cb48ff98532dc0b59fece379734f6dd50a3cf73c1ab842a32bb1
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
-- factor set (factor_copy: the TOTP and the passkeys), and the TOTP's recovery_left, mfa_pending_until and mfa_locked_until; mfa_fields calls it
-- after each write of a factor, a code or a mark of the user. No statement writes the copy by hand.
-- Law: IdentityPredicates.factor_on_set
CREATE OR REPLACE FUNCTION identity.mfa_summary(uid uuid) RETURNS void LANGUAGE sql AS $$
  UPDATE public.users u SET mfa_confirmed_at = v.mfa_confirmed_at, recovery_left = v.recovery_left, mfa_pending_until = v.mfa_pending_until,
      mfa_locked_until = v.mfa_locked_until
  FROM (
    SELECT
      identity.factor_copy(uid) AS mfa_confirmed_at,
      CASE WHEN identity.totp_on(uid) THEN nullif((SELECT count(*) FROM public.recovery r WHERE r.user_id = uid AND r.used_at IS NULL AND r.deleted_at IS NULL), 0) END AS recovery_left,
      CASE WHEN NOT identity.totp_on(uid) AND f.created_at > identity.cut('F', uid) THEN f.pending_until END AS mfa_pending_until,
      CASE WHEN identity.totp_on(uid) THEN f.locked_until END AS mfa_locked_until
    FROM public.users x LEFT JOIN public.mfa f ON f.user_id = x.id AND f.deleted_at IS NULL
    WHERE x.id = uid
  ) v
  WHERE u.id = uid AND (u.mfa_confirmed_at, u.recovery_left, u.mfa_pending_until, u.mfa_locked_until)
    IS DISTINCT FROM (v.mfa_confirmed_at, v.recovery_left, v.mfa_pending_until, v.mfa_locked_until)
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
-- sign in (signs_in, read after the delete in its own transaction): condition 4 of the credential-write check (round table 102, A3). A passkey a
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
