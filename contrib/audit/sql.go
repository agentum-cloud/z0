// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package audit

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

const function = platform.Audit

// Requests and votes already keep their authors.
var coreAudited = []string{"decision", "flow"}

// SQL is the migration file of the trail: the function, and for each stored resource of rs, and for decisions and flows, the trigger
// that calls it after every insert, update and delete. It skips a resource that has no table, a Private one, the resource audit and the names in off. An
// edge may lead to a resource that is not in rs, a module's. The statements
// are idempotent: run it again, after a resource is added, as a new migration file. The user fields come from the schema (a field of the
// table z0 keeps itself is none of them), so a column a trigger of yours adds is not in the trail.
// Law: Audit.audit_row_of_commit
func SQL(rs []z0.Interface, off ...string) (string, error) {
	return trailSQL(rs, false, off)
}

// BusinessSQL prints just the application triggers for a protected installation.
func BusinessSQL(rs []z0.Interface, off ...string) (string, error) { return trailSQL(rs, true, off) }

func trailSQL(rs []z0.Interface, business bool, off []string) (string, error) {
	ts, err := triggersOf(rs, off)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if !business {
		b.WriteString(function)
	}
	for _, t := range ts {
		if business && slices.Contains(coreAudited, t.resource) {
			continue
		}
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
			case f.Secret || name == "setting" && f.Name == "value": // Law: Sealed.rewrap_same_plain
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
			if _, system := kept[k]; system || k == "secrets" {
				continue
			}
			user = append(user, k)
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
