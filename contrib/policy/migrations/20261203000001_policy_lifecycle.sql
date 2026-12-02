-- The lifecycle's additions to the module's SQL: apply after 20261203000000_policy.sql.

-- A removed (soft-deleted) version stays out of the life of a policy: its status never changes, and neither the head, an approval nor a
-- trail row names it.
CREATE FUNCTION policy_version_removed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF OLD.deleted_at IS NOT NULL AND NEW.status IS DISTINCT FROM OLD.status THEN
    RAISE EXCEPTION 'policy_versions: a removed version does not change status' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER policy_version_removed BEFORE UPDATE ON policy_versions FOR EACH ROW EXECUTE FUNCTION policy_version_removed();

CREATE FUNCTION policy_head_live() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM policy_versions WHERE id IN (NEW.active_id, NEW.previous_id) AND deleted_at IS NOT NULL) THEN
    RAISE EXCEPTION 'policy_head: the head names a removed version' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER policy_head_live BEFORE INSERT OR UPDATE ON policy_head FOR EACH ROW EXECUTE FUNCTION policy_head_live();

CREATE FUNCTION policy_version_live() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM policy_versions WHERE id = NEW.policy_version_id AND deleted_at IS NOT NULL) THEN
    RAISE EXCEPTION '%: the version is removed', TG_TABLE_NAME USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER policy_approval_live BEFORE INSERT ON policy_approvals FOR EACH ROW EXECUTE FUNCTION policy_version_live();
CREATE TRIGGER policy_activation_live BEFORE INSERT ON policy_activations FOR EACH ROW EXECUTE FUNCTION policy_version_live();

-- The trail hashes every field of the row but the chain, the kind of the actor and the agent behind it included (lifecycle.TrailRow.Sum).
CREATE OR REPLACE FUNCTION policy_activation_stamp() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM policy_versions WHERE id = NEW.policy_version_id AND status IN ('active', 'retired')) THEN
    RAISE EXCEPTION 'policy_activations: a trail row names a version that is or was active' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  PERFORM pg_advisory_xact_lock(hashtext('policy_activations'));
  NEW.seq := nextval('policy_activation_seq');
  NEW.report_digest := (SELECT report_digest FROM policy_versions WHERE id = NEW.policy_version_id);
  NEW.prev_hash := (SELECT hash FROM policy_activations ORDER BY seq DESC LIMIT 1);
  NEW.hash := encode(sha256(convert_to(concat_ws('|', coalesce(NEW.prev_hash, ''), NEW.seq, NEW.policy_version_id, coalesce(NEW.from_version_id::text, ''),
    NEW.kind, coalesce(NEW.created_by, ''), coalesce(NEW.actor_kind, ''), coalesce(NEW.via, ''), (SELECT digest FROM policy_versions WHERE id = NEW.policy_version_id),
    coalesce(NEW.report_digest, ''), NEW.reason, coalesce(NEW.request_id, '')), 'UTF8')), 'hex');
  RETURN NEW;
END $$;

-- The head keeps the hash of the last trail row as of its last write, and an activation writes the head after its trail row: a check reads it
-- into its report, so every activation makes every earlier report (and the approvals bound to it) stale, even when an earlier version is in
-- force again. A head that names a version is never emptied: the seed's "nothing in force" is then only the first start.
CREATE FUNCTION policy_head_chain() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'UPDATE' AND OLD.active_id IS NOT NULL AND NEW.active_id IS NULL THEN
    RAISE EXCEPTION 'policy_head: a head that names a version is never emptied' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  NEW.trail_hash := (SELECT hash FROM policy_activations ORDER BY seq DESC LIMIT 1);
  RETURN NEW;
END $$;
CREATE TRIGGER policy_head_chain BEFORE INSERT OR UPDATE ON policy_head FOR EACH ROW EXECUTE FUNCTION policy_head_chain();

-- Every row of the trail moves the head's copy of the chain at once (the head's own trigger copies it at every write of the head), so no
-- activation, however it is written, leaves a report made before it fresh.
CREATE FUNCTION policy_activation_chain() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE policy_head SET trail_hash = NEW.hash;
  RETURN NULL;
END $$;
CREATE TRIGGER policy_activation_chain AFTER INSERT ON policy_activations FOR EACH ROW EXECUTE FUNCTION policy_activation_chain();
