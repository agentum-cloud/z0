-- The names of identity before v0.5.0: each column is renamed, never dropped and added, so its values stay.
-- Rename columns of "users" table
ALTER TABLE "users" RENAME COLUMN "recovery_left" TO "recovery_codes_left";
ALTER TABLE "users" RENAME COLUMN "mfa_pending_until" TO "authenticator_confirm_until";
ALTER TABLE "users" RENAME COLUMN "mfa_locked_until" TO "authenticator_locked_until";
ALTER TABLE "users" RENAME COLUMN "signup_client" TO "signup_client_id";
-- Rename a column of "api_keys" table
ALTER TABLE "api_keys" RENAME COLUMN "minted_by_family" TO "minted_by_session";
-- Rename columns of "sessions" table
ALTER TABLE "sessions" RENAME COLUMN "client" TO "client_id";
ALTER TABLE "sessions" RENAME COLUMN "clients" TO "client_ids";
-- Rename columns and indexes of "invitations" table
ALTER TABLE "invitations" RENAME COLUMN "state" TO "status";
ALTER TABLE "invitations" RENAME COLUMN "token_hash" TO "token_digest";
ALTER INDEX "invitations_state_created_at_id_idx" RENAME TO "invitations_status_created_at_id_idx";
ALTER INDEX "invitations_token_hash_idx" RENAME TO "invitations_token_digest_idx";
-- Rename a column of "signing_keys" table
ALTER TABLE "signing_keys" RENAME COLUMN "retire_at" TO "published_until";
-- Rename a column and an index of "oauth_clients" table, and its value 'invitation'
ALTER TABLE "oauth_clients" RENAME COLUMN "signup" TO "signup_mode";
ALTER INDEX "oauth_clients_signup_created_at_id_idx" RENAME TO "oauth_clients_signup_mode_created_at_id_idx";
UPDATE "oauth_clients" SET "signup_mode" = 'invitation_only' WHERE "signup_mode" = 'invitation';
-- Rename the values of "purpose" of "passkey_challenge" table
ALTER TABLE "passkey_challenge" DROP CONSTRAINT "passkey_challenge_purpose_check";
UPDATE "passkey_challenge" SET "purpose" = CASE "purpose" WHEN 'reg' THEN 'registration' ELSE 'authentication' END;
ALTER TABLE "passkey_challenge" ADD CONSTRAINT "passkey_challenge_purpose_check" CHECK (purpose = ANY (ARRAY['registration'::text, 'authentication'::text]));
-- Z0:sql identity 7a9f6bb787e8ea3fe63e82c6409f7b3592c2f883b792e33f13feae80bdd9324f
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
