-- The check's additions to the module's SQL: apply after 20261203000001_policy_lifecycle.sql.

-- The trail also hashes what the activation acknowledged (the codes of the findings it named, lifecycle.TrailRow.Acknowledged), last. The row
-- is append-only (policy_activations_once), so what was acknowledged can never be edited out of the trail.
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
    coalesce(NEW.report_digest, ''), NEW.reason, coalesce(NEW.request_id, ''), coalesce(NEW.acknowledged, '')), 'UTF8')), 'hex');
  RETURN NEW;
END $$;
