-- The predicates of identity, one SQL function each, read by every statement of the module (story 18.8 P2; z0-laws IdentityPredicates): the cut of a
-- user, "the user can act", "the session is live" (with the browser's idle limit, the setting the caller reads in the reading transaction), "the login is
-- fresh", "a second factor is on", "the user holds a credential", the account page's filter of a session record and the end of a user's credentials. A
-- session record ends in the transaction that leaves its family with no unrevoked row, and follows its rows (identity.session_settle). "A second factor is
-- on" has one copy, users.mfa_confirmed_at (RT96, F11): identity.mfa.confirmed_at goes. Apply after 20270102000000_identity_client_metadata_resource.sql.

-- cut(k, uid): the instant at or below which a row of kind k of the user is dead, '-infinity' for a user with no mark (or no user). S: a login row (a
-- token, a browser session, a pending step, an open code); K: a key, a grant or a link; F: a second factor. Any other k is 'infinity': nothing is live.
-- Law: IdentityPredicates.cut_spellings
CREATE FUNCTION identity.cut(k text, uid uuid) RETURNS timestamptz LANGUAGE sql STABLE PARALLEL SAFE AS $$
  SELECT CASE WHEN k IN ('S', 'K', 'F') THEN coalesce((SELECT CASE k WHEN 'S' THEN greatest(u.sessions_valid_after, u.factors_reset_at)
                                                                   WHEN 'K' THEN greatest(u.credentials_changed_at, u.factors_reset_at)
                                                                   ELSE u.factors_reset_at END
                                                       FROM public.users u WHERE u.id = uid), '-infinity')
              ELSE 'infinity' END
$$;

-- can_act(uid): the user is neither disabled nor deleted.
CREATE FUNCTION identity.can_act(uid uuid) RETURNS boolean LANGUAGE sql STABLE PARALLEL SAFE AS $$
  SELECT EXISTS (SELECT 1 FROM public.users u WHERE u.id = uid AND u.disabled_at IS NULL AND u.deleted_at IS NULL)
$$;

-- session_live(t, idle): the row is not revoked, not expired, of a user who can act, made above the user's cut S, and, for a browser session, used within
-- idle seconds (the setting identity.browser.idle_ttl as the reading transaction reads it; NULL refuses every browser row). Never NULL.
-- Law: IdentityPredicates.browser_sites_agree
CREATE FUNCTION identity.session_live(t identity.token, idle float8) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT coalesce(t.revoked_at IS NULL AND t.expires_at > now()
    AND (t.kind <> 'browser' OR coalesce(t.used_at, t.created_at) > now() - idle * interval '1 second')
    AND identity.can_act(t.actor) AND t.created_at > identity.cut('S', t.actor), false)
$$;

-- login_fresh(t, idle, w): the session is live and its login is at most w seconds old (OpenID Connect max_age: fresh at exactly w).
-- Law: IdentityPredicates.reauth_boundary
CREATE FUNCTION identity.login_fresh(t identity.token, idle float8, w float8) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT identity.session_live(t, idle) AND coalesce(now() <= t.auth_time + w * interval '1 second', false)
$$;

-- factor_on(uid): the second factor of the user is on, the one copy: confirmed above the user's last factor reset.
-- Law: IdentityPredicates.factor_column_exact
CREATE FUNCTION identity.factor_on(uid uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS (SELECT 1 FROM public.users u WHERE u.id = uid AND u.mfa_confirmed_at > identity.cut('F', uid))
$$;

-- holds_credential(uid, idle): the user holds a password, a second factor that is on, a live session row of any kind, a key that is not deleted,
-- not expired and above the cut K, or a link that is not deleted and above the cut K.
-- Law: IdentityPredicates.owner_old_covers
CREATE FUNCTION identity.holds_credential(uid uuid, idle float8) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS (SELECT 1 FROM identity.password p WHERE p.user_id = uid)
    OR identity.factor_on(uid)
    OR EXISTS (SELECT 1 FROM identity.token t WHERE t.actor = uid AND identity.session_live(t, idle))
    OR EXISTS (SELECT 1 FROM public.api_keys k WHERE k.actor_id = uid AND k.deleted_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > now())
                 AND k.created_at > identity.cut('K', uid))
    OR EXISTS (SELECT 1 FROM public.login_identities l WHERE l.user_id = uid AND l.deleted_at IS NULL AND l.created_at > identity.cut('K', uid))
$$;

-- session_listed(s, idle): the account page's filter of a session record: not ended, not expired and, for a browser session, used within idle seconds.
-- Law: IdentityPredicates.listed_iff_live
CREATE FUNCTION identity.session_listed(s public.sessions, idle float8) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT coalesce(s.deleted_at IS NULL AND s.expires_at > now() AND (s.kind <> 'browser' OR s.last_used_at > now() - idle * interval '1 second'), false)
$$;

-- end_credentials(uid, proof): the SQL part of the end of a user's credentials, in the transaction of a password reset or of the proof of an address
-- (the caller patches the user through the engine, credentials_changed_at and, for the first proof of an address, mfa_confirmed_at cleared by the Hook
-- of User, and deletes the keys, grants and links through the engine): every token row is revoked and the open codes deleted; the proof of an address
-- (proof) also deletes the password, the second factor (pending or on) and its recovery codes, so nothing a pre-hijacker set survives.
-- Law: IdentityPredicates.proofNew_clears_holds
CREATE FUNCTION identity.end_credentials(uid uuid, proof boolean) RETURNS void LANGUAGE sql AS $$
  UPDATE identity.token SET revoked_at = now() WHERE actor = uid AND revoked_at IS NULL;
  DELETE FROM identity.otp WHERE user_id = uid AND used_at IS NULL;
  DELETE FROM identity.password WHERE user_id = uid AND proof;
  DELETE FROM identity.recovery WHERE user_id = uid AND proof;
  DELETE FROM identity.mfa WHERE user_id = uid AND proof;
$$;

-- The cut and "can act" in the triggers, by the functions.
CREATE OR REPLACE FUNCTION identity.users_cut_tokens() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE identity.token SET revoked_at = now() WHERE actor = NEW.id AND revoked_at IS NULL AND created_at <= identity.cut('S', NEW.id);
  RETURN NULL;
END $$;

CREATE OR REPLACE FUNCTION identity.key_minter_check() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.minted_by_token <> '' THEN
    IF TG_OP = 'INSERT' THEN
      PERFORM 1 FROM identity.token t JOIN public.users u ON u.id = t.actor
        WHERE t.id = NEW.minted_by_token::uuid AND t.kind = 'access' AND t.client_id IS NULL AND t.actor = NEW.actor_id
          AND t.revoked_at IS NULL AND t.expires_at > clock_timestamp() AND identity.can_act(u.id)
          AND string_to_array(NEW.scopes, ' ') <@ t.scopes AND NOT 'identity:keys' = ANY (string_to_array(NEW.scopes, ' '))
          AND string_to_array(NEW.audience, ' ') <@ t.audience
        FOR SHARE OF t, u;
    ELSE
      PERFORM 1 FROM identity.token t JOIN public.users u ON u.id = t.actor
        WHERE t.id = NEW.minted_by_token::uuid AND t.kind = 'access' AND t.client_id IS NULL
          AND t.revoked_at IS NULL AND t.expires_at > clock_timestamp() AND identity.can_act(u.id)
        FOR SHARE OF t, u;
    END IF;
    IF NOT FOUND THEN
      RAISE EXCEPTION 'identity: the minter''s token is no longer valid';
    END IF;
    -- a mint or an activate stamped at or below the cut of the key's user (cut K) is refused, read from the user row in this transaction: every cut
    -- deletes the user's keys in its own, so a key at or below it would be one the cut missed (Offboard.cut_inv)
    PERFORM 1 FROM public.users k WHERE k.id = NEW.actor_id
      AND CASE WHEN TG_OP = 'INSERT' THEN NEW.created_at ELSE NEW.updated_at END > identity.cut('K', k.id);
    IF NOT FOUND THEN
      RAISE EXCEPTION 'identity: the key is at or below the cut of its user';
    END IF;
  END IF;
  NEW.minted_by_token := '';
  RETURN NEW;
END $$;

-- A session record follows its family in the transaction of each write of the family's rows: the largest expires_at of its unrevoked rows, a browser
-- record's last use its row's, and ended (deleted_at and updated_at the instant, its end lowered to it, a new version) when no unrevoked row is left.
-- In place of session_extend (it only raised) and session_mirror (it lowered the end to the revoke's instant and left the record listed). The record
-- mirrors its rows, which are the truth every verifier reads, so the end is the database's, in the transaction of the revoke, whatever made it (a
-- statement, a trigger): no deleted_by and no outbox row of session; the event is the revoke's cause (a logout, a reset, a mark, a delete).
-- Law: IdentityPredicates.revoke_ends_family
DROP TRIGGER token_session_extend ON identity.token;
DROP TRIGGER token_session_mirror ON identity.token;
DROP FUNCTION identity.session_extend();
DROP FUNCTION identity.session_mirror();
CREATE FUNCTION identity.session_settle() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE e timestamptz;
BEGIN
  PERFORM 1 FROM public.sessions WHERE id = NEW.family AND deleted_at IS NULL;
  IF NOT FOUND THEN
    RETURN NULL;
  END IF;
  SELECT max(expires_at) INTO e FROM identity.token WHERE family = NEW.family AND revoked_at IS NULL;
  IF e IS NULL THEN
    UPDATE public.sessions SET deleted_at = now(), updated_at = now(), expires_at = least(expires_at, now()), version = version + 1 WHERE id = NEW.family AND deleted_at IS NULL;
  ELSE
    UPDATE public.sessions s SET expires_at = e,
        last_used_at = CASE WHEN NEW.kind = 'browser' THEN coalesce(NEW.used_at, s.last_used_at) ELSE s.last_used_at END
      WHERE s.id = NEW.family AND s.deleted_at IS NULL
        AND (s.expires_at IS DISTINCT FROM e OR NEW.kind = 'browser' AND NEW.used_at IS NOT NULL AND s.last_used_at IS DISTINCT FROM NEW.used_at);
  END IF;
  RETURN NULL;
END $$;
CREATE TRIGGER token_session_settle AFTER INSERT OR UPDATE OF revoked_at, expires_at, used_at ON identity.token FOR EACH ROW
  WHEN (NEW.client_id IS NULL AND NEW.kind IN ('access', 'refresh', 'browser')) EXECUTE FUNCTION identity.session_settle();

-- A browser family has one row: the use of a session and its end read one row.
CREATE UNIQUE INDEX token_browser_family ON identity.token (family) WHERE kind = 'browser';

-- F11: one copy of "a second factor is on", users.mfa_confirmed_at. The summary of the factor on the user reads it, and the user's trigger fires on it.
CREATE OR REPLACE FUNCTION identity.mfa_summary(uid uuid) RETURNS void LANGUAGE sql AS $$
  UPDATE public.users u SET recovery_left = v.recovery_left, mfa_pending_until = v.mfa_pending_until, mfa_locked_until = v.mfa_locked_until
  FROM (
    SELECT
      CASE WHEN identity.factor_on(uid) THEN nullif((SELECT count(*) FROM identity.recovery r WHERE r.user_id = uid AND r.used_at IS NULL), 0) END AS recovery_left,
      CASE WHEN NOT identity.factor_on(uid) AND f.created_at > identity.cut('F', uid) THEN f.pending_until END AS mfa_pending_until,
      CASE WHEN identity.factor_on(uid) THEN f.locked_until END AS mfa_locked_until
    FROM public.users x LEFT JOIN identity.mfa f ON f.user_id = x.id
    WHERE x.id = uid
  ) v
  WHERE u.id = uid AND (u.recovery_left, u.mfa_pending_until, u.mfa_locked_until) IS DISTINCT FROM (v.recovery_left, v.mfa_pending_until, v.mfa_locked_until)
$$;

CREATE OR REPLACE FUNCTION identity.issued_max(uid uuid) RETURNS timestamptz LANGUAGE plpgsql AS $$
DECLARE g timestamptz;
BEGIN
  IF to_regclass('public.oauth_grants') IS NOT NULL THEN
    SELECT max(updated_at) INTO g FROM public.oauth_grants WHERE actor_id = uid AND revoked_at IS NULL AND deleted_at IS NULL;
  END IF;
  RETURN greatest(g,
    (SELECT max(created_at) FROM identity.token WHERE actor = uid AND revoked_at IS NULL),
    (SELECT max(created_at) FROM identity.otp WHERE user_id = uid),
    (SELECT max(created_at) FROM public.api_keys WHERE actor_id = uid AND deleted_at IS NULL),
    (SELECT max(created_at) FROM public.login_identities WHERE user_id = uid AND deleted_at IS NULL),
    (SELECT max(created_at) FROM identity.mfa WHERE user_id = uid),
    (SELECT mfa_confirmed_at FROM public.users WHERE id = uid));
END $$;

DROP TRIGGER mfa_fields_change ON identity.mfa;
ALTER TABLE identity.mfa DROP COLUMN confirmed_at;
CREATE TRIGGER mfa_fields_change AFTER UPDATE OF created_at, locked_until, pending_until ON identity.mfa FOR EACH ROW
  WHEN (OLD.created_at IS DISTINCT FROM NEW.created_at OR OLD.locked_until IS DISTINCT FROM NEW.locked_until OR OLD.pending_until IS DISTINCT FROM NEW.pending_until)
  EXECUTE FUNCTION identity.mfa_fields();
DROP TRIGGER users_mfa_fields ON public.users;
CREATE TRIGGER users_mfa_fields AFTER UPDATE OF factors_reset_at, mfa_confirmed_at ON public.users FOR EACH ROW
  WHEN (OLD.factors_reset_at IS DISTINCT FROM NEW.factors_reset_at OR OLD.mfa_confirmed_at IS DISTINCT FROM NEW.mfa_confirmed_at)
  EXECUTE FUNCTION identity.mfa_fields();
