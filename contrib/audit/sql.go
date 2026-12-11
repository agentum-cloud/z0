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
// used only when it names this resource and this record, so a write core did not announce (raw SQL, a Part parent's bump) is names only
// and an update with no user field changed leaves no row. The row's time is the one the write stamped on the record (updated_at, or
// deleted_at for a delete, which leaves updated_at alone), so it is the instant of the request, shared by the event and the record; a write
// core did not announce has no stamp and takes the transaction's now().
//
// The function pins its search_path to pg_catalog, the schema the migration runs in (the one that holds audits) and pg_temp last, so a
// temporary table of a session named audits cannot take the trail of its writes. The DO block reads that schema when the function is made.
const function = `DO $z0$ BEGIN EXECUTE format($f$CREATE OR REPLACE FUNCTION z0_audit() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog, %I, pg_temp AS $$
DECLARE
  w jsonb := NULLIF(current_setting('z0.write', true), '')::jsonb;
  o jsonb := CASE WHEN TG_OP = 'UPDATE' THEN to_jsonb(OLD) END;
  n jsonb := to_jsonb(NEW);
  known boolean := w IS NOT NULL AND w->>'resource' = TG_ARGV[0] AND w->>'id' = NEW.id::text;
  op text; ch jsonb; stamped timestamptz;
BEGIN
  stamped := CASE WHEN known THEN GREATEST(NEW.updated_at, (n->>'deleted_at')::timestamptz) ELSE now() END;
  op := CASE WHEN known THEN w->>'op' WHEN TG_OP = 'INSERT' THEN 'create'
    WHEN o->>'deleted_at' IS NULL AND n->>'deleted_at' IS NOT NULL THEN 'delete'
    WHEN o->>'deleted_at' IS NOT NULL AND n->>'deleted_at' IS NULL THEN 'restore' ELSE 'update' END;
  SELECT COALESCE(jsonb_object_agg(f.key, CASE
      WHEN NOT known OR f.value = 'true' OR w->'hidden' ? f.key THEN '{"changed":true}'::jsonb
      WHEN o IS NULL THEN n->f.key
      ELSE jsonb_build_array(o->f.key, n->f.key) END), '{}') INTO ch
    FROM jsonb_each(TG_ARGV[1]::jsonb) f
    WHERE CASE WHEN o IS NULL THEN n->f.key <> 'null' ELSE o->f.key IS DISTINCT FROM n->f.key END;
  IF NOT known AND op = 'update' AND ch = '{}' THEN RETURN NULL; END IF;
  INSERT INTO audits (id, version, created_at, updated_at, created_by, created_kind, created_via, resource, record_id, op, action, handler, request_id, changes)
  VALUES (gen_random_uuid(), 1, stamped, stamped, NULLIF(current_setting('z0.actor', true), ''),
    NULLIF(current_setting('z0.kind', true), ''), NULLIF(current_setting('z0.via', true), ''), TG_ARGV[0], NEW.id::text, op,
    CASE WHEN known THEN NULLIF(w->>'action', '') END, NULLIF(current_setting('z0.handler', true), ''),
    NULLIF(current_setting('z0.request_id', true), ''), ch);
  RETURN NULL;
END $$
$f$, current_schema()); END $z0$;
`

// SQL is the migration file of the trail: the function, and for each stored resource of rs the trigger that calls it after every insert
// and update. It skips a resource that has no table, the resource audit and the names in off. The statements are idempotent: run it
// again, after a resource is added, as a new migration file. The user fields come from the schema (a field of the table z0 keeps
// itself is none of them), so a column a trigger of yours adds is not in the trail.
func SQL(rs []z0.Interface, off ...string) (string, error) {
	ops, err := z0.Operations(rs)
	if err != nil {
		return "", err
	}
	system, err := z0.ConditionFields(bare{})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(function)
	for _, s := range rs {
		name := z0.ResourceName(s)
		if name == "audit" || slices.Contains(off, name) {
			continue
		}
		i := slices.IndexFunc(ops, func(o z0.Operation) bool { return o.Resource == name && o.Op == z0.OpList })
		if i < 0 { // Unstored: no list, no table
			continue
		}
		fs, err := z0.ConditionFields(s)
		if err != nil {
			return "", err
		}
		user := map[string]bool{}
		for _, f := range fs {
			if !slices.ContainsFunc(system, func(g z0.FieldInfo) bool { return g.Name == f.Name }) {
				user[f.Name] = f.Secret
			}
		}
		j, _ := json.Marshal(user) // a map of strings to booleans always marshals
		table := strings.ReplaceAll(strings.TrimPrefix(ops[i].Path, "/"), "-", "_")
		fmt.Fprintf(&b, "\nCREATE OR REPLACE TRIGGER %q AFTER INSERT OR UPDATE ON %q FOR EACH ROW EXECUTE FUNCTION z0_audit('%s', '%s');\n",
			table+"_audit", table, name, strings.ReplaceAll(string(j), "'", "''"))
	}
	return b.String(), nil
}

// bare is a resource of one field nobody names: its condition fields, less that one, are the columns z0 keeps itself.
type bare struct{ z0.Schema }

func (bare) Fields() []z0.Field { return []z0.Field{z0.String("z0_bare_field")} }
