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
// every row of the record (its resource AND id), (c) masks the input key of the rows of the trail of each approval_request whose input core
// masked in this transaction (the setting z0.masked, which core's erase leaves: core masks approval_requests.input and flow_runs.input itself,
// with or without this plugin), and (d) writes one row, op erase, with no changes: who and when are kept, no value is. The rows of the other
// records are left as they are. A reused id restarts at version 1, so the rows of a record from its last erase row on are its incarnation's.
// Law: Audit.erase_scrubs
const function = `DO $z0$ BEGIN EXECUTE format($f$CREATE OR REPLACE FUNCTION z0_audit() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog, %I, pg_temp AS $$
DECLARE
  w jsonb := NULLIF(current_setting('z0.write', true), '')::jsonb;
  o jsonb := CASE WHEN TG_OP <> 'INSERT' THEN to_jsonb(OLD) END;
  n jsonb := CASE WHEN TG_OP <> 'DELETE' THEN to_jsonb(NEW) END;
  known boolean := n IS NOT NULL AND w IS NOT NULL AND w->>'resource' = TG_ARGV[0] AND w->>'id' = n->>'id';
  mark CONSTANT jsonb := '{"changed":true}'; op text; ch jsonb; stamped timestamptz; ou timestamptz := (o->>'updated_at')::timestamptz; rid text; ids text[];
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

// coreAudited are the resources of core the trail keeps beside the app's own, though no app lists them: the history of a decision and of
// a flow is its rows (docs/audit.md). The other resources of core have no trigger.
var coreAudited = []string{"decision", "flow"}

// SQL is the migration file of the trail: the function, and for each stored resource of rs, and for core's decision and flow, the trigger
// that calls it after every insert, update and delete. It skips a resource that has no table, a Private one, the resource audit and the names in off. An
// edge may lead to a resource that is not in rs, a module's. The statements
// are idempotent: run it again, after a resource is added, as a new migration file. The user fields come from the schema (a field of the
// table z0 keeps itself is none of them), so a column a trigger of yours adds is not in the trail.
// Law: Audit.audit_row_of_commit
func SQL(rs []z0.Interface, off ...string) (string, error) {
	ts, err := triggersOf(rs, off)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(function)
	for _, t := range ts {
		fmt.Fprintf(&b, "\nCREATE OR REPLACE TRIGGER %q AFTER INSERT OR UPDATE OR DELETE ON %q FOR EACH ROW EXECUTE FUNCTION z0_audit('%s', '%s');\n",
			t.name(), t.table, t.resource, strings.ReplaceAll(t.list(), "'", "''"))
	}
	return b.String(), nil
}

// trigger is the trigger of one resource: the two arguments of its call are the resource and the JSON list of its user fields. sealed are the fields that it
// leaves out, a Secret or a Digest.
type trigger struct {
	resource, table string
	fields, sealed  []string
}

func (t trigger) name() string { return t.table + "_audit" }

func (t trigger) list() string {
	j, _ := json.Marshal(t.fields) // a list of strings always marshals
	return string(j)
}

// triggersOf are the triggers that SQL prints for rs and off, in its order. The start compares the database with the same list.
func triggersOf(rs []z0.Interface, off []string) (ts []trigger, err error) {
	system, err := z0.Columns(bare{})
	if err != nil {
		return nil, err
	}
	isSystem := func(name string) bool {
		return slices.ContainsFunc(system, func(g z0.FieldInfo) bool { return g.Name == name })
	}
	add := func(name, table string, user, sealed []string) {
		slices.Sort(user)
		ts = append(ts, trigger{name, table, user, sealed})
	}
	for _, s := range rs {
		// one resource at a time: the target of an edge may be a module's (identity.User), which the list of an application does not have
		name, table := z0.ResourceName(s), z0.TableName(s)
		if name == "audit" || table == "" || slices.Contains(off, name) {
			continue
		}
		fs, err := z0.Columns(s)
		if err != nil {
			return nil, err
		}
		user, sealed := []string{}, []string(nil) // user is never null: the trigger walks the array
		for _, f := range fs {
			switch {
			case isSystem(f.Name):
			case f.Secret: // Law: Sealed.rewrap_same_plain
				sealed = append(sealed, f.Name)
			default:
				user = append(user, f.Name)
			}
		}
		add(name, table, user, sealed)
	}
	// no schema of core's is public: its user fields are the properties its get answers, less those a resource of one field answers too
	// (the columns z0 keeps), and core keeps no Secret
	ops, err := z0.Operations([]z0.Interface{bare{}})
	if err != nil {
		return nil, err
	}
	kept, err := answered(ops, "bare")
	if err != nil {
		return nil, err
	}
	for _, name := range coreAudited {
		if slices.Contains(off, name) {
			continue
		}
		props, err := answered(ops, name)
		if err != nil {
			return nil, err
		}
		user := []string{}
		for k := range props {
			if _, ok := kept[k]; !ok {
				user = append(user, k)
			}
		}
		add(name, name+"s", user, nil)
	}
	return ts, nil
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

// bare is a resource of one field nobody names: its columns, less that one, are the columns z0 keeps itself, and what its get answers is
// those columns and that one.
type bare struct{ z0.Schema }

func (bare) Fields() []z0.Field { return []z0.Field{z0.String("nobody_names_this_field")} }
