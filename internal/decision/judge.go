// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

// The codes of a refusal of [z0.Refuse], and the row it names when no row of the table refused.
const (
	codeForbidden    = "forbidden"
	codeUndetermined = "undetermined"
	rowDefault       = "default"
)

// ErrUngoverned is what a Rule of the judge returns when no table is in force for its resource: the resource's own Policy then decides.
var ErrUngoverned = errors.New("z0: no rule in force governs this resource")

// Kinds are the kinds of a caller a row may test; "unknown" and "system" are never issued to a token but a row may name them.
var Kinds = []string{"person", "agent", "service", "unknown", "system"}

// TokenKinds are the kinds of a token a row may test ($request.token): a credential fact the verifier sets. A token whose kind is none
// of these (or none is claimed) has no kind to test.
var TokenKinds = []string{"session", "access", "key", "oauth", "delegation", "run"}

// App is what a table is checked against: the resources of the app that runs, by name, and the scopes a module declares that no
// operation names. It is read from core's resources, never kept per process.
type App struct {
	Resources map[string]model.Resource
	Scopes    []string
}

// AppOf is the App of the resources rs and the module's scopes.
func AppOf(rs []model.Resource, scopes ...string) App {
	a := App{Resources: map[string]model.Resource{}, Scopes: scopes}
	for _, r := range rs {
		a.Resources[r.Name] = r
	}
	return a
}

// ScopeNames are the scopes a $request.scopes cell may name, sorted: those of every resource, and the module's.
func (a App) ScopeNames() []string {
	out := slices.Clone(a.Scopes)
	for _, r := range a.Resources {
		out = append(out, r.ScopeNames()...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Core is what only the root knows of a request, which the judge asks: the credential of the token of ctx (ok false: no principal),
// whether core's rules allow req as the principal of ctx (else as the actor and the kind of req), and the answer of a refusal for a
// token that lacks a scope (true: it was written).
type Core struct {
	Credential        func(ctx context.Context) (Credential, bool)
	Allowed           func(ctx context.Context, req model.Request) error
	InsufficientScope func(w http.ResponseWriter, r *http.Request, err error) bool
}

// Options are what the app gives the judge beyond its resources: whether it wires the decision tables, the ids the first tables let
// manage them, the app's seed file, and the scopes no operation names.
type Options struct {
	Tables   bool
	Owners   []string
	SeedFile string
	Scopes   []string
}

// judge is core's judge of every resource: the version in force of the permission table of a resource, read in the transaction of the
// request, decides; with none, [ErrUngoverned].
type Judge struct {
	cat      App
	core     Core
	tables   bool
	owners   []string
	seedFile string
	mu       sync.Mutex
	seen     map[string]compiledTable // by resource
}

// New is the judge of the resources rs of an app.
func New(rs []model.Resource, core Core, o Options) *Judge {
	return &Judge{cat: AppOf(rs, o.Scopes...), core: core, tables: o.Tables, owners: o.Owners, seedFile: o.SeedFile}
}

// Assembled, when not nil, is given the judge of every app the root assembles: how a test package above the root reaches the resources
// and the judge of an app it builds with z0.New, from the one source the root feeds, with no export of the root. Production leaves it nil.
var Assembled func(*Judge)

// App is what the judge checks a table against: the app's resources, core's three among them, and the module's scopes.
func (j *Judge) App() App { return j.cat }

// Deploy replaces a resource of the app the judge checks against, as a deploy that changes it would, and forgets what was compiled.
func (j *Judge) Deploy(r model.Resource) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.cat.Resources[r.Name] = r
	j.seen = nil
}

// Evaluate is POST /decisions/{id}/evaluate of body asked on rd as req, past the questions of who may ask it: its status and answer.
func (j *Judge) Evaluate(ctx context.Context, rd model.Reader, req model.Request, id string, body EvaluateBody) (int, map[string]any, error) {
	ev := &Evaluation{id: id, body: body}
	if err := j.find(rd, ev); err != nil {
		return 0, nil, err
	}
	err := j.run(ctx, rd, req, ev)
	return ev.status, ev.answer, err
}

// CredentialFrom is the credential of the request of ctx; the zero Credential without a principal.
func (j *Judge) CredentialFrom(ctx context.Context) Credential {
	cr, _ := j.core.Credential(ctx)
	return cr
}

// compiledTable is the compiled form of the last table read for a resource. It is kept by the content of the table, not by the id of the
// version: a transaction that activates and is then undone leaves a draft that may be edited under the same id and the same record version.
type compiledTable struct {
	raw  string
	plan *Plan
}

// Rules is the rule of resource: the table in force judges; with none, [ErrUngoverned].
func (j *Judge) Rules(resource string) model.Rule {
	return func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		if ev, ok := ctx.Value(evaluationKey{}).(*Evaluation); ok && resource == "decision" && req.Op == model.OpList { // the question of [judge.routes]
			ev.ran = true
			if ev.compute {
				ev.err = j.run(ctx, rd, req, ev)
			} else {
				ev.err = j.find(rd, ev)
			}
			return model.Deny(), ev.err
		}
		if activationStep(req, req.New) { // judged as the move it is a step of, which the table in force before it allowed
			return model.Allow(), nil
		}
		in, p, err := j.inForce(rd, resource)
		switch {
		case err != nil:
			return model.Deny(), err
		case p == nil && (j.tables || in.decision != ""): // no table in force where tables are wired, or a decision names it: closed
			return model.Deny(), nil
		case p == nil: // an app that wires no decision tables: the resource's own Policy (the bridge, until the Go rules are gone, S32)
			return model.Deny(), ErrUngoverned
		case p.Closed != "":
			return model.Deny(), nil
		}
		in.told, _ = ctx.Value(refusalKey{}).(*refusal)
		return p.answer(rd, in, req, j.CredentialFrom(ctx))
	}
}

// source is the decision table that judges a resource: its name and the id of its version in force.
type source struct {
	decision, version string
	told              *refusal // nil but in a question of [judge.routes]: z0.Allowed says no row, so the table tells it here
}

// refusal is what the table said of the request it refused.
type refusal struct{ decision, row, code, version string }

type refusalKey struct{}

func (s source) refuse(row, code string) model.Decision {
	if s.told != nil {
		*s.told = refusal{s.decision, row, code, s.version}
	}
	return model.Refuse(s.decision, row, code, s.version)
}

// inForce is the decision of resource and its version in force, compiled; a nil plan: there is none (the source names the decision
// when one names resource).
func (j *Judge) inForce(rd model.Reader, resource string) (source, *Plan, error) {
	ds, err := rd.List("decision", 1, model.CondEq("resource", resource))
	if err != nil || len(ds) == 0 {
		return source{}, nil, err
	}
	in := source{decision: Str(ds[0], "name"), version: Str(ds[0], "active_version_id")}
	if in.version == "" {
		return in, nil, nil
	}
	v, found, err := rd.Get("decision_version", in.version)
	if err != nil || !found || v["status"] != StatusActive || v["decision_id"] != ds[0]["id"] {
		return in, nil, err
	}
	return in, j.compiled(resource, v["table"]), nil
}

// compiled is the plan of the table of resource against the running catalogue. A table that names what the catalogue lacks gives a closed
// plan, said once on stderr.
func (j *Judge) compiled(resource string, table any) *Plan {
	raw, err := json.Marshal(table)
	if err != nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if c, ok := j.seen[resource]; ok && c.raw == string(raw) {
		return c.plan
	}
	p := PlanOf(j.cat, resource, raw)
	if p.Closed != "" {
		slog.Warn("closed, no rule: "+resource, "error", p.Closed)
	}
	if j.seen == nil {
		j.seen = map[string]compiledTable{}
	}
	j.seen[resource] = compiledTable{string(raw), p}
	return p
}

// PlanOf is the plan of the table raw of resource, checked once: a table the check refuses gives a closed plan with no rows, the faults
// its reason.
func PlanOf(cat App, resource string, raw []byte) *Plan {
	t, err := CheckDecisionTable(cat, resource, raw)
	if err != nil {
		return &Plan{Closed: resource + ": " + err.Error()}
	}
	return Compile(cat, cat.Resources[resource], t.Table)
}

// answer is the compiled scope of the request, and when it refuses, the row that did. What the request alone decides and a write of a
// stored record outside the scope are refused here; a record that is not stored (a create, the record a write leaves, a restore) is
// core's to refuse, and it asks for the row then (z0.Explain).
func (p *Plan) answer(rd model.Reader, in source, req model.Request, cr Credential) (model.Decision, error) {
	f, all, ok, _, err := p.Scope(req, cr)
	if err != nil {
		return model.Deny(), err
	}
	if ok && all {
		return model.Allow(), nil
	}
	id := ""
	if req.Op != model.OpRestore { // the Reader lists live records only
		id = Str(req.Old, "id")
	}
	if ok {
		stored := true
		if id != "" {
			found, err := rd.List(req.Resource, 1, f, model.CondEq("id", id))
			if err != nil {
				return model.Deny(), err
			}
			stored = len(found) > 0
			// no record of that id at all (z0.Allowed of one not stored): core judges the record given, by f. The Reader lists live records
			// only: core refuses a question about a deleted one, but for the deleted ones a get asks about, which stay refused here.
			if !stored && !req.IncludeDeleted {
				there, err := rd.List(req.Resource, 1, model.CondEq("id", id))
				if err != nil {
					return model.Deny(), err
				}
				stored = len(there) == 0
			}
		}
		if stored {
			return model.Explain(model.Allow(f), func(holds func(model.Cond) (bool, error)) (model.Decision, error) {
				row, code, err := p.refusal(req, cr, holds)
				return in.refuse(row, code), err
			}), nil
		}
	}
	var holds func(model.Cond) (bool, error)
	if id != "" {
		holds = onStored(rd, req.Resource, id)
	}
	row, code, err := p.refusal(req, cr, holds)
	if err != nil {
		return model.Deny(), err
	}
	return in.refuse(row, code), nil
}

// refusal names the row that refused, in the order of the table: a deny row that is true; else one that cannot be judged; else, when no
// allow row is true, one of them that cannot be judged; else the default. A row on the record is judged by holds (nil: no record).
func (p *Plan) refusal(req model.Request, cr Credential, holds func(model.Cond) (bool, error)) (row, code string, err error) {
	as, ds, _, _, err := p.Gather(req, cr)
	if err != nil {
		return "", "", err
	}
	judged := func(m match) (model.Tri, error) {
		if m.row.when == nil {
			return model.TriTrue, nil
		}
		if v, ok := model.ConstOf(m.f); ok {
			return v, nil
		}
		if holds == nil { // nothing to judge it on: it says nothing
			return model.TriFalse, nil
		}
		return triOn(holds, m.f)
	}
	unknown := ""
	for _, m := range ds {
		v, err := judged(m)
		if err != nil || v == model.TriTrue {
			return m.row.key, codeForbidden, err
		}
		if v == model.TriUnknown && unknown == "" {
			unknown = m.row.key
		}
	}
	if unknown != "" {
		return unknown, codeUndetermined, nil
	}
	for _, m := range as {
		v, err := judged(m)
		if err != nil || v == model.TriTrue { // an allow row is true: what refuses is the fields it gives, or the new record
			return rowDefault, codeForbidden, err
		}
		if v == model.TriUnknown && unknown == "" {
			unknown = m.row.key
		}
	}
	if unknown != "" {
		return unknown, codeUndetermined, nil
	}
	return rowDefault, codeForbidden, nil
}

// Untabled are the resources of the app that no table in force rules, sorted: what a start that wires the tables names as closed.
func (j *Judge) Untabled(tx model.Tx) ([]string, error) {
	var out []string
	for name := range j.cat.Resources {
		ds, err := tx.List(ResDecision, model.Query{Filters: []model.Where{{Field: "resource", Type: model.String, Cmp: model.Eq, Value: name}},
			SortField: "created_at", SortType: model.Time, Limit: 1})
		if err != nil {
			return nil, err
		}
		in := false
		if id := ""; len(ds) == 1 {
			if id = Str(ds[0], "active_version_id"); id != "" {
				v, found, err := tx.Get(ResVersion, id)
				if err != nil {
					return nil, err
				}
				in = found && v["status"] == StatusActive && v["deleted_at"] == nil
			}
		}
		if !in {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out, nil
}

// Start seeds an app with no decision, and compiles every permission table in force, so that one the deploy made invalid is said at start and not at its first request.
func (j *Judge) Start(ctx context.Context, tx pgx.Tx) error {
	if err := j.seed(ctx, tx); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT d.resource, v."table"::text FROM decisions d JOIN decision_versions v ON v.id::text = d.active_version_id::text
		WHERE d.resource IS NOT NULL AND d.`+model.LiveSQL+` AND v.`+model.LiveSQL+` ORDER BY d.resource`)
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
