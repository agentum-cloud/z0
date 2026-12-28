-- z0_audit() as audit.SQL of v0.9.0 prints it: the trigger of a release before this one
DO $z0$ BEGIN EXECUTE format($f$CREATE OR REPLACE FUNCTION z0_audit() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog, %I, pg_temp AS $$
DECLARE
  w jsonb := NULLIF(current_setting('z0.write', true), '')::jsonb;
  o jsonb := CASE WHEN TG_OP <> 'INSERT' THEN to_jsonb(OLD) END;
  n jsonb := CASE WHEN TG_OP <> 'DELETE' THEN to_jsonb(NEW) END;
  known boolean := n IS NOT NULL AND w IS NOT NULL AND w->>'resource' = TG_ARGV[0] AND w->>'id' = n->>'id';
  op text; ch jsonb; stamped timestamptz; ou timestamptz := (o->>'updated_at')::timestamptz; rid text; ids text[];
BEGIN
  IF TG_OP = 'DELETE' THEN
    rid := o->>'id';
    ids := ARRAY(SELECT jsonb_array_elements_text(COALESCE(NULLIF(current_setting('z0.masked', true), ''), '[]')::jsonb));
    UPDATE audits SET changes = CASE WHEN jsonb_typeof(changes) = 'object'
        THEN (SELECT COALESCE(jsonb_object_agg(k, '{"changed":true}'::jsonb), '{}') FROM jsonb_object_keys(changes) k) ELSE '{}'::jsonb END
      WHERE resource = TG_ARGV[0] AND record_id = rid;
    IF cardinality(ids) > 0 THEN
      UPDATE audits SET changes = changes || '{"input":{"changed":true}}'::jsonb WHERE resource = 'approval_request' AND record_id = ANY(ids) AND changes ? 'input';
    END IF;
    INSERT INTO audits (id, version, created_at, updated_at, created_by, created_kind, created_via, resource, record_id, record_version, op, action, handler, request_id, changes)
    VALUES (gen_random_uuid(), 1, now(), now(), NULLIF(current_setting('z0.actor', true), ''),
      NULLIF(current_setting('z0.kind', true), ''), NULLIF(current_setting('z0.via', true), ''), TG_ARGV[0], rid, (o->>'version')::bigint + 1, 'erase',
      NULL, NULLIF(current_setting('z0.handler', true), ''), NULLIF(current_setting('z0.request_id', true), ''), '{}');
    RETURN NULL;
  END IF;
  stamped := CASE WHEN known THEN GREATEST((n->>'updated_at')::timestamptz, (n->>'deleted_at')::timestamptz)
    WHEN ou IS NULL THEN now()
    ELSE GREATEST(now(), LEAST(ou, now() + interval '1 second') + interval '1 microsecond') END;
  op := CASE WHEN known THEN w->>'op' WHEN TG_OP = 'INSERT' THEN 'create'
    WHEN o->>'deleted_at' IS NULL AND n->>'deleted_at' IS NOT NULL THEN 'delete'
    WHEN o->>'deleted_at' IS NOT NULL AND n->>'deleted_at' IS NULL THEN 'restore' ELSE 'update' END;
  SELECT COALESCE(jsonb_object_agg(f.key, CASE
      WHEN NOT known OR w->'hidden' ? f.key THEN '{"changed":true}'::jsonb
      WHEN o IS NULL THEN n->f.key
      ELSE jsonb_build_array(o->f.key, n->f.key) END), '{}') INTO ch
    FROM jsonb_array_elements_text(TG_ARGV[1]::jsonb) f(key)
    WHERE CASE WHEN o IS NULL THEN n->f.key <> 'null' ELSE o->f.key IS DISTINCT FROM n->f.key END;
  IF known THEN
    ch := ch || COALESCE((SELECT jsonb_object_agg(s, '{"changed":true}'::jsonb) FROM jsonb_array_elements_text(w->'secrets') s), '{}');
  END IF;
  IF NOT known AND op = 'update' AND ch = '{}' AND o->>'version' = n->>'version' THEN RETURN NULL; END IF;
  INSERT INTO audits (id, version, created_at, updated_at, created_by, created_kind, created_via, resource, record_id, record_version, op, action, handler, request_id, changes)
  VALUES (gen_random_uuid(), 1, stamped, stamped, NULLIF(current_setting('z0.actor', true), ''),
    NULLIF(current_setting('z0.kind', true), ''), NULLIF(current_setting('z0.via', true), ''), TG_ARGV[0], n->>'id', (n->>'version')::bigint, op,
    CASE WHEN known THEN NULLIF(w->>'action', '') END, NULLIF(current_setting('z0.handler', true), ''),
    NULLIF(current_setting('z0.request_id', true), ''), ch);
  RETURN NULL;
END $$
$f$, current_schema()); END $z0$;
