// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The codes of a refusal of [z0.Refuse], and the row it names when no row of the table refused.
const (
	codeForbidden    = "forbidden"
	codeUndetermined = "undetermined"
	rowDefault       = "default"
)

// judge is the rule source of [Decisions]: every resource is judged by the version in force of its permission table, read in the
// transaction of the request. A resource with no such table is closed.
type judge struct {
	mu   sync.Mutex
	seen map[string]compiledTable // by resource
}

// compiledTable is the compiled form of the last table read for a resource. It is kept by the content of the table, not by the id of the
// version: a transaction that activates and is then undone leaves a draft that may be edited under the same id and the same record version.
type compiledTable struct {
	raw  string
	plan *plan
}

func (j *judge) rules(resource string) z0.Rule {
	return func(ctx context.Context, rd z0.Reader, req z0.Request) (z0.Decision, error) {
		req.Resource = resource
		if activationStep(req, req.New) { // judged as the move it is a step of, which the table in force before it allowed
			return z0.Allow(), nil
		}
		name, p, err := j.inForce(rd, resource)
		if err != nil || p == nil || p.closed != "" {
			return z0.Deny(), err
		}
		return p.answer(rd, name, req, CredentialFrom(ctx))
	}
}

// inForce is the name of the decision of resource and its version in force, compiled; a nil plan: there is none.
func (j *judge) inForce(rd z0.Reader, resource string) (string, *plan, error) {
	ds, err := rd.List("decision", 1, z0.Eq("resource", resource))
	if err != nil || len(ds) == 0 {
		return "", nil, err
	}
	id := str(ds[0], "active_version_id")
	if id == "" {
		return "", nil, nil
	}
	v, found, err := rd.Get("decision_version", id)
	if err != nil || !found || v["status"] != StatusActive || v["decision_id"] != ds[0]["id"] {
		return "", nil, err
	}
	return str(ds[0], "name"), j.compiled(resource, v["table"]), nil
}

// compiled is the plan of the table of resource against the running catalogue. A table that names what the catalogue lacks gives a closed
// plan, said once on stderr.
func (j *judge) compiled(resource string, table any) *plan {
	raw, err := json.Marshal(table)
	if err != nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if c, ok := j.seen[resource]; ok && c.raw == string(raw) {
		return c.plan
	}
	cat := runningCatalogue()
	p := &plan{closed: "no table"}
	t, err := checkDecisionTable(cat, resource, raw)
	if err == nil {
		p = Compile(Document{Schema: 1, Tables: []Table{t.Table}}, cat, "").plans[resource]
		if p.closed != "" {
			slog.Warn("closed, no rule: "+resource, "error", p.closed)
		}
	} else {
		slog.Warn("closed, no rule: "+resource, "error", err.Error())
	}
	if j.seen == nil {
		j.seen = map[string]compiledTable{}
	}
	j.seen[resource] = compiledTable{string(raw), p}
	return p
}

// answer is the compiled scope of the request, and when it refuses, the row that did: for what the request alone decides, and for a write
// of a stored record that is outside the scope.
// ponytail: a create, and a write whose new record alone is outside the scope, are refused by core with no row (core matches a record
// that is not stored, the Reader cannot); a Decision that carries its reasons per filter when a caller needs the row there.
func (p *plan) answer(rd z0.Reader, name string, req z0.Request, cr Credential) (z0.Decision, error) {
	f, all, ok, _, err := p.scope(req, cr)
	if err != nil {
		return z0.Deny(), err
	}
	if ok && all {
		return z0.Allow(), nil
	}
	id := ""
	if req.Op != z0.OpRestore { // the Reader lists live records only
		id = str(req.Old, "id")
	}
	if ok {
		if id == "" {
			return z0.Allow(f), nil
		}
		in, err := rd.List(req.Resource, 1, f, z0.Eq("id", id))
		if err != nil || len(in) > 0 {
			return z0.Allow(f), err
		}
	}
	row, code, err := p.refusal(rd, req, cr, id)
	if err != nil {
		return z0.Deny(), err
	}
	return z0.Refuse(name, row, code), nil
}

// refusal names the row that refused, in the order of the table: a deny row that is true; else one that cannot be judged; else, when no
// allow row is true, one of them that cannot be judged; else the default. A row on the record is judged on the stored record id.
func (p *plan) refusal(rd z0.Reader, req z0.Request, cr Credential, id string) (row, code string, err error) {
	as, ds, _, _, err := p.gather(req, cr)
	if err != nil {
		return "", "", err
	}
	judged := func(m match) (tri, error) {
		if m.row.when == nil {
			return triTrue, nil
		}
		if v, ok := constant(m.f); ok {
			return v, nil
		}
		if id == "" { // nothing to judge it on: it says nothing
			return triFalse, nil
		}
		return storedTri(rd, req.Resource, id, m.f)
	}
	unknown := ""
	for _, m := range ds {
		v, err := judged(m)
		if err != nil || v == triTrue {
			return m.row.key, codeForbidden, err
		}
		if v == triUnknown && unknown == "" {
			unknown = m.row.key
		}
	}
	if unknown != "" {
		return unknown, codeUndetermined, nil
	}
	for _, m := range as {
		v, err := judged(m)
		if err != nil || v == triTrue { // an allow row is true: what refuses is the fields it gives, or the new record
			return rowDefault, codeForbidden, err
		}
		if v == triUnknown && unknown == "" {
			unknown = m.row.key
		}
	}
	if unknown != "" {
		return unknown, codeUndetermined, nil
	}
	return rowDefault, codeForbidden, nil
}

// start compiles every permission table in force, so that one the deploy made invalid is said at start and not at its first request.
func (j *judge) start(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `SELECT d.resource, v."table"::text FROM decisions d JOIN decision_versions v ON v.id::text = d.active_version_id::text
		WHERE d.resource IS NOT NULL AND d.deleted_at IS NULL AND v.deleted_at IS NULL ORDER BY d.resource`)
	if err != nil {
		return err
	}
	var resource, table string
	_, err = pgx.ForEachRow(rows, []any{&resource, &table}, func() error {
		j.compiled(resource, decoded(json.RawMessage(table)))
		return nil
	})
	return err
}
