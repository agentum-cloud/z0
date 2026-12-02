-- The SQL of the policy module, beside the tables z0 makes for PolicyVersion, PolicyHead, PolicyApproval and PolicyActivation.
-- Apply after the migration that creates policy_versions, policy_head, policy_approvals and policy_activations.

-- The number of a version, and the digest of its document (the sha256 of its jsonb text), made by the database. A version is written as a
-- draft; it leaves draft by the edges of its life only (draft to checked or discarded, checked to active or discarded, active to retired,
-- retired to active, retired to checked: a re-check of a rollback candidate) and never goes back; once it is past draft its document, title, reason,
-- parent and author never change. Its report and catalogue hash change only by a re-check (while it is checked or retired), never while it is active or
-- discarded; report_digest, the digest of the report an approval binds to, is made at every check (see below).
CREATE SEQUENCE policy_version_number;
CREATE FUNCTION policy_version_stamp() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'INSERT' THEN
    IF NEW.status <> 'draft' THEN
      RAISE EXCEPTION 'policy_versions: a version is written as a draft' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    NEW.number := nextval('policy_version_number');
  ELSE
    NEW.number := OLD.number;
    IF OLD.status <> NEW.status AND NOT ((OLD.status, NEW.status) IN (('draft', 'checked'), ('draft', 'discarded'), ('checked', 'active'),
        ('checked', 'discarded'), ('active', 'retired'), ('retired', 'active'), ('retired', 'checked'))) THEN
      RAISE EXCEPTION 'policy_versions: a version does not go from % to %', OLD.status, NEW.status USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF OLD.status <> 'draft' AND (NEW.document IS DISTINCT FROM OLD.document OR NEW.title IS DISTINCT FROM OLD.title
        OR NEW.reason IS DISTINCT FROM OLD.reason OR NEW.parent_id IS DISTINCT FROM OLD.parent_id
        OR NEW.description IS DISTINCT FROM OLD.description OR NEW.tags IS DISTINCT FROM OLD.tags OR NEW.created_by IS DISTINCT FROM OLD.created_by
        OR NEW.deleted_at IS DISTINCT FROM OLD.deleted_at) THEN
      RAISE EXCEPTION 'policy_versions: a version that is not a draft does not change' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    -- a re-check replaces the report of a checked or retired version; an active or discarded version keeps the one it has
    IF OLD.status NOT IN ('draft', 'checked', 'retired') AND (NEW.report IS DISTINCT FROM OLD.report OR NEW.catalogue_hash IS DISTINCT FROM OLD.catalogue_hash) THEN
      RAISE EXCEPTION 'policy_versions: the report of a version that is % does not change', OLD.status USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    -- the set of its writers (what "apart" is judged against) only grows once the version is past draft
    IF OLD.status <> 'draft' AND OLD.z0_writers IS NOT NULL AND (NEW.z0_writers IS NULL OR NOT NEW.z0_writers @> OLD.z0_writers) THEN
      RAISE EXCEPTION 'policy_versions: the writers of a version that is not a draft are never removed' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    -- a version the head points at is never discarded
    IF NEW.status = 'discarded' AND OLD.status <> 'discarded' AND EXISTS (SELECT 1 FROM policy_head WHERE active_id = OLD.id OR previous_id = OLD.id) THEN
      RAISE EXCEPTION 'policy_versions: a version the head points at is never discarded' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
  END IF;
  NEW.digest := encode(sha256(convert_to(NEW.document::text, 'UTF8')), 'hex');
  -- The report digest says what a check was computed against: the report, the catalogue hash, the document and the version in force now (the
  -- head's). It is made here at every check and re-check, so a re-check after the version in force changed gives a new digest even when the
  -- report text is the same, and the approvals of the earlier digest match nothing. A re-check with nothing changed gives the same digest.
  -- Other writes (an activation, a retirement) keep the digest the version has.
  IF NEW.report IS NOT NULL AND (NEW.status = 'checked' OR (TG_OP = 'UPDATE' AND NEW.status = 'retired' AND OLD.status = 'retired'
      AND (NEW.report IS DISTINCT FROM OLD.report OR NEW.catalogue_hash IS DISTINCT FROM OLD.catalogue_hash))) THEN
    NEW.report_digest := encode(sha256(convert_to(concat_ws('|', NEW.report::text, coalesce(NEW.catalogue_hash, ''), NEW.digest,
      coalesce((SELECT active_id::text FROM policy_head LIMIT 1), '')), 'UTF8')), 'hex');
  ELSIF TG_OP = 'UPDATE' THEN
    NEW.report_digest := OLD.report_digest;
  ELSE
    NEW.report_digest := NULL;
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER policy_version_stamp BEFORE INSERT OR UPDATE ON policy_versions FOR EACH ROW EXECUTE FUNCTION policy_version_stamp();

-- A version is never removed once it is more than a draft.
CREATE FUNCTION policy_version_keep() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF OLD.status <> 'draft' THEN
    RAISE EXCEPTION 'policy_versions: a version that is not a draft is kept' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  RETURN OLD;
END $$;
CREATE TRIGGER policy_version_keep BEFORE DELETE ON policy_versions FOR EACH ROW EXECUTE FUNCTION policy_version_keep();

-- One head row, and it points at a version that was checked: never at a draft or a discarded one.
CREATE UNIQUE INDEX policy_head_one ON policy_head ((true));
CREATE FUNCTION policy_head_check() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'UPDATE' AND NEW.deleted_at IS DISTINCT FROM OLD.deleted_at THEN
    RAISE EXCEPTION 'policy_head: the head is never removed' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  IF NEW.active_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM policy_versions WHERE id = NEW.active_id AND status IN ('checked', 'active', 'retired')) THEN
    RAISE EXCEPTION 'policy_head: the head points at a version that was not checked' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  IF NEW.previous_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM policy_versions WHERE id = NEW.previous_id AND status IN ('checked', 'active', 'retired')) THEN
    RAISE EXCEPTION 'policy_head: the version before the head is a version that was not checked' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER policy_head_check BEFORE INSERT OR UPDATE ON policy_head FOR EACH ROW EXECUTE FUNCTION policy_head_check();

-- One approval of a version by one person for one report (created_by is who z0 took from the token): a re-check makes a new report, and an
-- approval of an earlier one is a row that no longer matches the version's report_digest, so it counts for nothing.
CREATE UNIQUE INDEX policy_approvals_one_per_person ON policy_approvals (policy_version_id, created_by, report_digest) WHERE deleted_at IS NULL;

-- The approval is bound to the report digest of the version it names as it stands now, copied here so that no body names it.
CREATE FUNCTION policy_approval_stamp() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.created_by IS NULL OR btrim(NEW.created_by) = '' THEN
    RAISE EXCEPTION 'policy_approvals: an approval names who approved' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  NEW.report_digest := (SELECT report_digest FROM policy_versions WHERE id = NEW.policy_version_id AND status IN ('checked', 'retired'));
  IF NEW.report_digest IS NULL THEN
    RAISE EXCEPTION 'policy_approvals: only a checked or retired version that has a report is approved' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER policy_approval_stamp BEFORE INSERT ON policy_approvals FOR EACH ROW EXECUTE FUNCTION policy_approval_stamp();

-- The trail: seq, the digest of the version put in force and the hash chain are made here, in the transaction of the row, so no body names
-- them; one chain, so a transaction-scoped advisory lock queues two writers of it instead of letting them form a cycle.
CREATE SEQUENCE policy_activation_seq;
CREATE FUNCTION policy_activation_stamp() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM policy_versions WHERE id = NEW.policy_version_id AND status IN ('active', 'retired')) THEN
    RAISE EXCEPTION 'policy_activations: a trail row names a version that is or was active' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  PERFORM pg_advisory_xact_lock(hashtext('policy_activations'));
  NEW.seq := nextval('policy_activation_seq');
  NEW.report_digest := (SELECT report_digest FROM policy_versions WHERE id = NEW.policy_version_id);
  NEW.prev_hash := (SELECT hash FROM policy_activations ORDER BY seq DESC LIMIT 1);
  NEW.hash := encode(sha256(convert_to(concat_ws('|', coalesce(NEW.prev_hash, ''), NEW.seq, NEW.policy_version_id, coalesce(NEW.from_version_id::text, ''),
    NEW.kind, coalesce(NEW.created_by, ''), (SELECT digest FROM policy_versions WHERE id = NEW.policy_version_id), coalesce(NEW.report_digest, ''), NEW.reason, coalesce(NEW.request_id, '')), 'UTF8')), 'hex');
  RETURN NEW;
END $$;
CREATE TRIGGER policy_activation_stamp BEFORE INSERT ON policy_activations FOR EACH ROW EXECUTE FUNCTION policy_activation_stamp();

CREATE FUNCTION policy_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION '%: a row is written once and never changed or removed', TG_TABLE_NAME USING ERRCODE = 'integrity_constraint_violation';
END $$;
CREATE TRIGGER policy_approvals_once BEFORE UPDATE OR DELETE ON policy_approvals FOR EACH ROW EXECUTE FUNCTION policy_append_only();
CREATE TRIGGER policy_activations_once BEFORE UPDATE OR DELETE ON policy_activations FOR EACH ROW EXECUTE FUNCTION policy_append_only();
-- Removing the head would empty it and re-arm the seed.
CREATE TRIGGER policy_head_once BEFORE DELETE ON policy_head FOR EACH ROW EXECUTE FUNCTION policy_append_only();

-- Nothing empties a table of the module: not the versions, the head, the approvals or the trail (a truncate would wipe the hash chain).
CREATE FUNCTION policy_no_truncate() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION '%: the table is never emptied', TG_TABLE_NAME USING ERRCODE = 'integrity_constraint_violation';
END $$;
CREATE TRIGGER policy_versions_no_truncate BEFORE TRUNCATE ON policy_versions FOR EACH STATEMENT EXECUTE FUNCTION policy_no_truncate();
CREATE TRIGGER policy_head_no_truncate BEFORE TRUNCATE ON policy_head FOR EACH STATEMENT EXECUTE FUNCTION policy_no_truncate();
CREATE TRIGGER policy_approvals_no_truncate BEFORE TRUNCATE ON policy_approvals FOR EACH STATEMENT EXECUTE FUNCTION policy_no_truncate();
CREATE TRIGGER policy_activations_no_truncate BEFORE TRUNCATE ON policy_activations FOR EACH STATEMENT EXECUTE FUNCTION policy_no_truncate();
