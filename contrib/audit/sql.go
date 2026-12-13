// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package audit

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// function is the one trigger function. TG_ARGV[0] is the resource and TG_ARGV[1] the JSON object of its user fields, each true when it
// is a Secret or a Digest. It writes the row of the audits table in the transaction of the write; core's announcement (z0.write) is
// used only when it names this resource and this record, so a write core did not announce (raw SQL, a Part parent's bump) is names only.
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
// A DELETE is an erase (Core's erase, or a raw DELETE): in its own transaction, in this order, the function (a) masks the input of the
// approval_requests and flow_runs rows that name the record (its resource and id, or its id anywhere in the input) to the names of its members,
// (b) masks to names the changes of every row of the record (its resource AND id), (c) masks the input key of the rows of the trail of each
// approval_request of (a), and (d) writes one row, op erase, with no changes: who and when are kept, no value is. The rows of the other
// records are left as they are. A reused id restarts at version 1, so the rows of a record from its last erase row on are its incarnation's.
// Law: Audit.audit_row_of_commit
// Law: Audit.erase_scrubs
const function = `DO $z0$ BEGIN EXECUTE format($f$CREATE OR REPLACE FUNCTION z0_audit() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog, %I, pg_temp AS $$
DECLARE
  w jsonb := NULLIF(current_setting('z0.write', true), '')::jsonb;
  o jsonb := CASE WHEN TG_OP <> 'INSERT' THEN to_jsonb(OLD) END;
  n jsonb := CASE WHEN TG_OP <> 'DELETE' THEN to_jsonb(NEW) END;
  known boolean := n IS NOT NULL AND w IS NOT NULL AND w->>'resource' = TG_ARGV[0] AND w->>'id' = n->>'id';
  op text; ch jsonb; stamped timestamptz; ou timestamptz := (o->>'updated_at')::timestamptz; rid text; ids text[];
BEGIN
  IF TG_OP = 'DELETE' THEN
    rid := o->>'id';
    IF to_regclass('approval_requests') IS NOT NULL THEN
      WITH hit AS (UPDATE approval_requests SET input = CASE WHEN jsonb_typeof(input) = 'object'
          THEN (SELECT COALESCE(jsonb_object_agg(k, '{"changed":true}'::jsonb), '{}') FROM jsonb_object_keys(input) k) ELSE '{}'::jsonb END
        WHERE input IS NOT NULL AND ((resource = TG_ARGV[0] AND record_id = rid) OR strpos(input::text, '"' || rid || '"') > 0) RETURNING id)
      SELECT COALESCE(array_agg(id::text), '{}') INTO ids FROM hit;
    END IF;
    IF to_regclass('flow_runs') IS NOT NULL THEN
      UPDATE flow_runs SET input = CASE WHEN jsonb_typeof(input) = 'object'
          THEN (SELECT COALESCE(jsonb_object_agg(k, '{"changed":true}'::jsonb), '{}') FROM jsonb_object_keys(input) k) ELSE '{}'::jsonb END
        WHERE input IS NOT NULL AND (record_id = rid OR strpos(input::text, '"' || rid || '"') > 0);
    END IF;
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
      WHEN NOT known OR f.value = 'true' OR w->'hidden' ? f.key THEN '{"changed":true}'::jsonb
      WHEN o IS NULL THEN n->f.key
      ELSE jsonb_build_array(o->f.key, n->f.key) END), '{}') INTO ch
    FROM jsonb_each(TG_ARGV[1]::jsonb) f
    WHERE CASE WHEN o IS NULL THEN n->f.key <> 'null' ELSE o->f.key IS DISTINCT FROM n->f.key END;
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

// coreAudited are the resources of core the trail keeps beside the app's own, though no app lists them: the history of a decision and of
// a flow is its rows (RT98, docs/audit.md). The other resources of core have no trigger.
var coreAudited = []string{"decision", "flow"}

// SQL is the migration file of the trail: the function, and for each stored resource of rs, and for core's decision and flow, the trigger
// that calls it after every insert, update and delete. It skips a resource that has no table, the resource audit and the names in off. The statements
// are idempotent: run it again, after a resource is added, as a new migration file. The user fields come from the schema (a field of the
// table z0 keeps itself is none of them), so a column a trigger of yours adds is not in the trail.
func SQL(rs []z0.Interface, off ...string) (string, error) {
	ops, err := z0.Operations(rs)
	if err != nil {
		return "", err
	}
	system, err := z0.ConditionFields(bare{})
	if err != nil {
		return "", err
	}
	isSystem := func(name string) bool {
		return slices.ContainsFunc(system, func(g z0.FieldInfo) bool { return g.Name == name })
	}
	var b strings.Builder
	b.WriteString(function)
	trigger := func(name string, user map[string]bool) {
		i := slices.IndexFunc(ops, func(o z0.Operation) bool { return o.Resource == name && o.Op == z0.OpList })
		if i < 0 { // Unstored: no list, no table
			return
		}
		j, _ := json.Marshal(user) // a map of strings to booleans always marshals
		table := strings.ReplaceAll(strings.TrimPrefix(ops[i].Path, "/"), "-", "_")
		fmt.Fprintf(&b, "\nCREATE OR REPLACE TRIGGER %q AFTER INSERT OR UPDATE OR DELETE ON %q FOR EACH ROW EXECUTE FUNCTION z0_audit('%s', '%s');\n",
			table+"_audit", table, name, strings.ReplaceAll(string(j), "'", "''"))
	}
	for _, s := range rs {
		name := z0.ResourceName(s)
		if name == "audit" || slices.Contains(off, name) {
			continue
		}
		fs, err := z0.ConditionFields(s)
		if err != nil {
			return "", err
		}
		user := map[string]bool{}
		for _, f := range fs {
			if !isSystem(f.Name) {
				user[f.Name] = f.Secret
			}
		}
		trigger(name, user)
	}
	// no schema of core's is public: its user fields are the properties its get answers, less those a resource of one field answers too
	// (the columns z0 keeps), and core keeps no Secret
	bareOps, err := z0.Operations([]z0.Interface{bare{}})
	if err != nil {
		return "", err
	}
	kept, err := answered(bareOps, "bare")
	if err != nil {
		return "", err
	}
	for _, name := range coreAudited {
		if slices.Contains(off, name) {
			continue
		}
		props, err := answered(ops, name)
		if err != nil {
			return "", err
		}
		user := map[string]bool{}
		for k := range props {
			if _, ok := kept[k]; !ok {
				user[k] = false
			}
		}
		trigger(name, user)
	}
	return b.String(), nil
}

// answered is the properties of the JSON Schema that the get of the resource name answers.
func answered(ops []z0.Operation, name string) (map[string]json.RawMessage, error) {
	i := slices.IndexFunc(ops, func(o z0.Operation) bool { return o.Resource == name && o.Op == z0.OpGet })
	if i < 0 {
		return nil, fmt.Errorf("audit: no get of the resource %q", name)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	err := json.Unmarshal(ops[i].OutputSchema, &schema)
	return schema.Properties, err
}

// bare is a resource of one field nobody names: its condition fields, less that one, are the columns z0 keeps itself, and what its get
// answers is those columns and that one.
type bare struct{ z0.Schema }

func (bare) Fields() []z0.Field { return []z0.Field{z0.String("nobody_names_this_field")} }
