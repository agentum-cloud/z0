// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package platform

import "strings"

// function is the one trigger function. TG_ARGV[0] is the resource and TG_ARGV[1] the JSON array of its user fields, a Secret or a Digest
// left out: a Secret's column holds a fresh seal on every write (so it would read as changed by every write, a rewrap's included), and a
// Digest's says nothing to a reader. Core's announcement names the Secret fields whose value the write changed (secrets, compared opened), and
// each is {"changed":true}; a rewrap is not announced, so it names none and leaves no row. It writes the row of the audits table in the
// transaction of the write; core's announcement (z0.write) is used only when it names this resource and this record, so a write core did not
// announce (raw SQL, a Part parent's bump) is names only.
// A field it names in hidden is {"changed":true}, but for the side it names in keep_old or keep_new, which the writer saw or sent: a create has its
// value, an update [old, new] with {"changed":true} in the place of the other side. A program that names no side to keep has none kept.
// Each row carries the version the record has after the write (record_version), and an update that moved the version leaves a row even
// when no user field changed (a Part parent's bump: its changes are {}), so the rows of a record are its versions 1, 2, 3 with no gap; an
// update that changed neither leaves none. The row's time is the one the write stamped on the record (updated_at, or
// deleted_at for a delete, which leaves updated_at alone), so it is the instant of the request, shared by the event and the record; a write
// core did not announce has no stamp and takes the transaction's now(), raised above the record's own updated_at as it was before the write
// (one microsecond after it) so that its row never sorts before the row of the write that stamped the record. The raise stops one second
// past now(), the room for a clock that runs ahead: updated_at is a column a raw writer can set, and the time of its own audit row is not
// its to choose (a later row of the record is ordered by record_version).
//
// The function pins its search_path to pg_catalog, the schema the migration runs in (the one that holds audits) and pg_temp last, so a
// temporary table of a session named audits cannot take the trail of its writes. The DO block reads that schema when the function is made.
//
// A DELETE is an erase (Core's erase, or a raw DELETE): in its own transaction, in this order, the function (b) masks to names the changes of
// every row of the record (its resource AND id), (c) on one login masks the input and the reason in the rows of the trail of each approval_request, and the reasons of its votes, whose input core
// masked in this transaction (the setting z0.masked, which core's erase leaves: core masks approval_requests.input and flow_runs.input itself,
// with or without this plugin), and (d) writes one row, op erase, with no changes: who and when are kept, no value is. The rows of the other
// records are left as they are. A reused id restarts at version 1, so the rows of a record from its last erase row on are its incarnation's.
// Law: Audit.erase_scrubs
const Audit = `DO $z0$ BEGIN EXECUTE format($f$CREATE OR REPLACE FUNCTION z0_audit() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog, %I, pg_temp AS $$
DECLARE
  w jsonb := NULLIF(current_setting('z0.write', true), '')::jsonb;
  o jsonb := CASE WHEN TG_OP <> 'INSERT' THEN to_jsonb(OLD) END;
  n jsonb := CASE WHEN TG_OP <> 'DELETE' THEN to_jsonb(NEW) END;
  known boolean := n IS NOT NULL AND w IS NOT NULL AND w->>'resource' = TG_ARGV[0] AND w->>'id' = n->>'id';
  mark CONSTANT jsonb := '{"changed":true}'; op text; ch jsonb; stamped timestamptz; ou timestamptz := (o->>'updated_at')::timestamptz; rid text; ids text[];
BEGIN
  IF TG_OP = 'DELETE' THEN
    rid := o->>'id';
` + requestIDs + `    UPDATE audits SET changes = CASE WHEN jsonb_typeof(changes) = 'object'
        THEN (SELECT COALESCE(jsonb_object_agg(k, '{"changed":true}'::jsonb), '{}') FROM jsonb_object_keys(changes) k) ELSE '{}'::jsonb END
      WHERE resource = TG_ARGV[0] AND record_id = rid;
` + requestChanges + `    INSERT INTO audits (id, version, created_at, updated_at, created_by, created_kind, created_via, resource, record_id, record_version, op, action, handler, request_id, changes)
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
      WHEN NOT (k.old_side OR k.new_side) THEN mark
      WHEN o IS NULL THEN n->f.key
      ELSE jsonb_build_array(CASE WHEN k.old_side THEN o->f.key ELSE mark END, CASE WHEN k.new_side THEN n->f.key ELSE mark END) END), '{}') INTO ch
    FROM jsonb_array_elements_text(TG_ARGV[1]::jsonb) f(key)
    CROSS JOIN LATERAL (SELECT COALESCE(w->'hidden' ? f.key, false) AS it) hidden
    CROSS JOIN LATERAL (SELECT known AND o IS NOT NULL AND (NOT hidden.it OR COALESCE(w->'keep_old' ? f.key, false)) AS old_side,
      known AND (NOT hidden.it OR COALESCE(w->'keep_new' ? f.key, false)) AS new_side) k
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
`

// Only a single-login trail can contain the input and the reason of an approval request.
const requestIDs = `    ids := ARRAY(SELECT jsonb_array_elements_text(COALESCE(NULLIF(current_setting('z0.masked', true), ''), '[]')::jsonb));
`
const requestChanges = `    IF cardinality(ids) > 0 THEN
      UPDATE audits SET changes = changes || (SELECT jsonb_object_agg(k, '{"changed":true}'::jsonb) FROM unnest(ARRAY['input', 'reason']) k WHERE changes ? k)
        WHERE resource = 'approval_request' AND record_id = ANY(ids) AND changes ?| ARRAY['input', 'reason'];
      UPDATE audits SET changes = changes || '{"reason":{"changed":true}}'::jsonb
        WHERE resource = 'approval' AND record_id IN (SELECT id::text FROM approvals WHERE approval_request_id = ANY(ARRAY(SELECT v::uuid FROM unnest(ids) v WHERE pg_input_is_valid(v, 'uuid')))) AND changes ? 'reason';
    END IF;
`

// AuditSQL is the same invoker with every table qualified.
// Law: Duties.invoker
func AuditSQL() string {
	sql, _, _ := strings.Cut(Audit, "$f$, current_schema()")
	sql = strings.TrimPrefix(sql, "DO $z0$ BEGIN EXECUTE format($f$")
	return strings.NewReplacer(" ids text[];", "", requestIDs, "", requestChanges, "",
		"FUNCTION z0_audit", `FUNCTION "public"."z0_audit"`, "pg_catalog, %I, pg_temp", "pg_catalog, pg_temp", "UPDATE audits", `UPDATE "public"."audits"`, "INTO audits", `INTO "public"."audits"`).Replace(sql) + ";\n"
}
