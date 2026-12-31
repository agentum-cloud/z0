// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
	"github.com/agentum-cloud/z0/internal/wirejson"
)

// rowDefault is the row a refusal names when no row of the table refused.
const rowDefault = model.RowDefault

// defaultRow is how that is named: a row that is keyed so too has nothing to do with it, nor has its title.
var defaultRow = model.RowName{Key: rowDefault}

// kindUnknown is the word a row tests for a caller whose kind nobody said ($request.kind). It differs on purpose from [model.KindUnknown], the
// zero value "", which a condition could not tell from an empty text.
const kindUnknown = "unknown"

// Kinds are the kinds of a caller a row may test; kindUnknown is never issued to a token but a row may name it. No request is z0 itself.
var Kinds = []string{string(model.KindPerson), string(model.KindAgent), string(model.KindService), kindUnknown}

// TokenRun is the kind of the token of a flow run, the one kind core issues itself; a verifier mints the others.
const TokenRun = "run"

// TokenKinds are the kinds of a token a row may test ($request.token): a credential fact the verifier sets. A token whose kind is none
// of these (or none is claimed) has no kind to test.
var TokenKinds = []string{"session", "access", "key", "oauth", "delegation", TokenRun}

// App is what a table is checked against: the resources of the app that runs, by name (the scope names a schema declares are theirs), and the
// methods of a login a module declares. It is read from core's resources, never kept per process.
type App struct {
	Resources    map[string]model.Resource
	LoginMethods []string // the closed domain of $request.amr; none declared: an open string (core names no method of a login)
	Handlers     []string // the names of the registered handlers, the domain of $request.handler (unknown_handler); nil: a test's, not checked
}

// AppOf is the App of the resources rs.
func AppOf(rs []model.Resource) App {
	a := App{Resources: map[string]model.Resource{}}
	for _, r := range rs {
		a.Resources[r.Name] = r
	}
	return a
}

// ScopeNames are the scopes a $request.scopes cell may name, sorted: those of every resource (derived and declared).
func (a App) ScopeNames() []string {
	var out []string
	for _, r := range a.Resources {
		out = append(out, r.ScopeNames()...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Options are the platform's rules and the catalogue and checks given to the judge.
type Options struct {
	Seed []SeedDoc // the first tables and flows of the platform's modules, in order
	// Declares gives the module that declares each resource (z0.Plugin.Schemas).
	Declares     map[string]string
	LoginMethods []string
	Handlers     []string // the names of the app's handlers (z0.Plugin.Handler), set at assembly
	// Needs is the check of the handlers' Needs on a resource, asked in the transaction of the activation of a table of it (ctx is the Hook's,
	// with the table being activated in force for its rule): an error refuses the activation. Nil asks nothing.
	Needs func(ctx context.Context, resource string) error
	// SeedFlow is the flow Hook's check of a seed flow's definition, asked with nothing saved (the root reads it with the flow engine; decision
	// imports no flow package): the form a version of it would hold and the resources it calls. Nil: a seed flow is never put in force by the
	// start, it stays a draft.
	SeedFlow func(ctx context.Context, req model.Request, definition any) (stored any, calls []string, err error)
	// ReadyMade is the table that a save keeps in the place of the choice of a ready-made rule, and that choice with every answer filled in; ok is false for a table
	// that is no choice (decision imports nothing of the ready-made rules). Nil: there are none.
	ReadyMade func(resource string, table any) (made, choice any, ok bool, err error)
}

// judge is core's judge of every resource: the version in force of the permission table of a resource, read in the transaction of the
// request, decides; with none the resource is closed.
type Judge struct {
	bound map[string]string // module slots of this protected installation, by slot
	// Around, when not nil, wraps the rule the judge gives each resource. It is a seam of the tests above the root (set from the callback of
	// [Assembled], before the root asks for the rules): a test asks the reference evaluator inside the transaction of a request, or lets
	// requests through while it sets a state up. Production leaves it nil.
	Around func(resource string, rule model.JudgeFunc) model.JudgeFunc

	cat       App
	core      func(ctx context.Context, req model.Request) error               // whether core's rules allow req as the actor of ctx: only the root knows
	needs     func(ctx context.Context, resource string) error                 // Options.Needs
	flowCalls func(context.Context, model.Request, any) (any, []string, error) // Options.SeedFlow
	readyMade func(string, any) (any, any, bool, error)                        // Options.ReadyMade
	seed      []seedTable                                                      // the entries of Options.Seed, in the order given
	ofZ0      []SeedDoc                                                        // the documents of Options.Seed that z0's own modules give
	declares  map[string]string                                                // Options.Declares
	waiting   []waitingSeed                                                    // what Declare found of them that is not in force, for Say (the start alone calls both)
	met       meeting                                                          // what Declare found of the resources the start serves for the first time
	mu        sync.Mutex
	seen      map[string]compiledTable // by resource
}

// New is the judge of the resources rs of an app.
func New(rs []model.Resource, allowed func(ctx context.Context, req model.Request) error, o Options) *Judge {
	cat := AppOf(rs)
	cat.LoginMethods, cat.Handlers = o.LoginMethods, o.Handlers
	seed, _ := seedOf(o.Seed) // CheckSeeds ran before assembly
	ofZ0 := slices.DeleteFunc(slices.Clone(o.Seed), func(d SeedDoc) bool { return !d.OfZ0 })
	return &Judge{ofZ0: ofZ0, cat: cat, core: allowed, needs: o.Needs, flowCalls: o.SeedFlow, readyMade: o.ReadyMade, seed: seed, declares: o.Declares}
}

// Assembled, when not nil, is given the judge of every app the root assembles: how a test package above the root reaches the resources
// and the judge of an app it builds with z0.New, from the one source the root feeds, with no export of the root. Production leaves it nil.
var Assembled func(*Judge)

// App is what the judge checks a table against: the app's resources, core's three among them.
func (j *Judge) App() App { return j.cat }

// Deploy replaces a resource of the app the judge checks against, as a deploy that changes it would, and forgets what was compiled.
func (j *Judge) Deploy(r model.Resource) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.cat.Resources[r.Name] = r
	j.seen = nil
}

// Evaluate is POST /decisions/{id}/evaluate of body asked on rd as req, with no rules asked of who may: its status and answer.
func (j *Judge) Evaluate(ctx context.Context, rd model.Reader, req model.Request, id string, body EvaluateBody) (int, map[string]any, error) {
	dec, found, err := rd.Get(model.ResDecision, id)
	if err != nil || !found {
		return 0, nil, err
	}
	ans, err := j.evaluate(ctx, rd, req, model.Asks{}, dec, body)
	if a, ok := errors.AsType[*model.Answer](err); ok {
		out := map[string]any{"code": a.Code, "detail": a.Detail}
		maps.Copy(out, a.Members)
		return a.Status, out, nil
	}
	return http.StatusOK, ans, err
}

// credentialFrom is the credential of the token of the request of ctx; the zero Credential without a token.
func credentialFrom(ctx context.Context) Credential {
	t := model.ActorFrom(ctx).Token
	if t == nil {
		return Credential{}
	}
	return CredentialOf(t.Scopes, t.Claims)
}

// compiledTable is the compiled form of the last table read for a resource. It is kept by the content of the table, not by the id of the
// version, so a plan is never served for content it was not compiled from.
type compiledTable struct {
	raw  string
	plan *Plan
}

// Rules is the rule of resource: the table in force judges; with none the resource is closed, always.
func (j *Judge) Rules(resource string) model.JudgeFunc {
	rule := func(ctx context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
		if model.IsStep(req) { // judged as the action it is a step of, which the table in force before it allowed
			return model.Allow(), nil
		}
		var (
			in  source
			p   *Plan
			err error
		)
		current := true // only the table in force names the fields an audit row keeps no value of (Hides): another plan would name its own
		switch a := ctx.Value(activatingKey{}).(type) {
		case shipped: // an owner lookup: only a table of the platform judges, with no fallback to the live one
			current = false
			if t, ok := a[resource]; ok {
				in, p = source{decision: t.Name}, j.seedPlan(ctx, rd, resource, t.Table)
				if p.Closed != "" { // said, as compiled does: the start says why the hand-over refused
					slog.Warn("closed, no table: "+resource, "error", p.Closed)
				}
			}
		case activating:
			if a.resource != resource {
				in, p, err = j.inForce(rd, resource)
				break
			}
			var raw []byte // the Needs asked as a version is activated
			current = false
			raw, err = json.Marshal(a.table)
			in, p = a.in, PlanOf(j.cat, resource, raw)
		default:
			in, p, err = j.inForce(rd, resource)
		}
		switch {
		case err != nil:
			return model.Deny(), err
		case p == nil || p.Closed != "": // no table in force, or one that cannot be read: closed
			d := model.Verdict{Undecided: true, NoTable: p == nil && current}
			if set, ok := rd.(interface{ OwnerIDs() (string, error) }); ok && d.NoTable && req.Actor != "" && !model.IsQuestion(ctx) && !model.IsProbe(ctx) { // the 403 of who is signed in says it
				ids, err := set.OwnerIDs()
				if err != nil {
					return model.Deny(), err
				}
				d.NoOwner = ids == ""
			}
			return d, nil
		}
		var name nameFn // a question (z0.Allowed, the gate's own asks) and a probe name nothing: the depth of the naming is one
		if j.core != nil && !model.IsQuestion(ctx) && !model.IsProbe(ctx) {
			name = func(w *model.Why, holds func(model.Cond) (bool, error)) error {
				return j.name(ctx, rd, p, in, req, w, holds)
			}
		}
		cr, err := credentialFor(ctx, rd, req.Actor, p.owner)
		if err != nil {
			return model.Deny(), err
		}
		d, err := p.answerNaming(rd, in, req, cr, model.WritesAsked(ctx) && req.Op == model.OpPatch, name)
		if !current { // the engine then reads the table in force itself (the Hides of the resource)
			d.Hides, d.HidesKnown = nil, false
		}
		return d, err
	}
	if j.Around != nil {
		return j.Around(resource, rule)
	}
	return rule
}

// Hides is the fields some allow get row of the table in force of resource leaves out, sorted ([model.Resource.Hides]); every field when no row of it
// reads, when the table in force is closed (a table core cannot parse shows nothing), and every field when none is in force (Rules closes the resource then).
func (j *Judge) Hides(resource string) func(ctx context.Context, rd model.Reader) ([]string, error) {
	return func(_ context.Context, rd model.Reader) ([]string, error) {
		_, p, err := j.inForce(rd, resource)
		if err != nil {
			return nil, err
		}
		if p == nil { // closed, as Rules treats it: it shows nothing, so it hides every field
			j.mu.Lock()
			res := j.cat.Resources[resource]
			j.mu.Unlock()
			p = &Plan{res: res, Closed: resource + ": no table in force"}
		}
		return p.hides(), nil
	}
}

// Patchable says whether some allow row of the table in force of resource may judge a patch by a run of the flow flowID: the request a call
// of an action on a record past its From is judged as (the engine derives no action then), with none of which that call is refused by the
// table, never action_refused. The rows are bound as the run acts (runPrincipal of the root): the action patch, the kind service, through
// no handler and not anonymous, and the actor the flow's id, which is no owner, every other fact NULL (the run's chain, its token, its instant),
// and a row not FALSE then may judge it. A row of another action, of a person's edit or of another actor is none; a row whose test the fold leaves NULL
// counts, and so does a table whose rows cannot be bound so, so the save warns only of a call no run of this flow can meet. inForce is false
// when no table is in force (or it is closed): the resource refuses every call, and the table that comes later decides. err is a read's.
func (j *Judge) Patchable(rd model.Reader, resource, flowID string) (patch, inForce bool, err error) {
	_, p, err := j.inForce(rd, resource)
	if err != nil || p == nil || p.Closed != "" {
		return false, false, err
	}
	env := Facts{}.env(p.res)
	env.Slots["request"] = condition.Slot{Fields: env.Slots["request"].Fields, Rec: map[string]any{"action": string(model.OpPatch), "kind": string(model.KindService), "anonymous": false, "handler": ""}}
	env.Slots["actor"] = condition.Slot{Fields: env.Slots["actor"].Fields, Rec: map[string]any{"id": flowID, "present": true, "owner": false}}
	as, _, err := p.boundRows(env)
	return err != nil || len(as) > 0, true, nil // a bind fault: it warns and never refuses, so it says nothing
}

// source is the decision table that judges a resource: its name and the id of its version in force.
type source struct{ decision, version string }

func (s source) refuse(row model.RowName, code string) model.Verdict {
	d := model.Refuse(s.decision, row.Key, code, s.version)
	d.Why.RowTitle = row.Title
	return d
}

// inForce is the decision of resource and its version in force, compiled; a nil plan: there is none (the source names the decision
// when one names resource).
func (j *Judge) inForce(rd model.Reader, resource string) (source, *Plan, error) {
	in, table, ok, err := inForce(rd, resource)
	if err != nil || !ok {
		return in, nil, err
	}
	return in, j.compiled(resource, table), nil
}

// inForce is the one reader of what is in force for resource: the source that names its decision (set when a decision names resource) and
// the table of the live active version of that decision, with ok false when there is none. The version must be the decision's own.
func inForce(rd model.Reader, resource string) (in source, table any, ok bool, err error) {
	ds, err := rd.List(model.ResDecision, 1, model.CondEq("resource", resource))
	if err != nil || len(ds) == 0 {
		return source{}, nil, false, err
	}
	in = source{decision: versionlife.Str(ds[0], "name"), version: versionlife.Str(ds[0], "active_version_id")}
	if in.version == "" {
		return in, nil, false, nil
	}
	v, found, err := rd.Get(model.ResDecisionVersion, in.version)
	if err != nil || !found || v["decision_id"] != ds[0]["id"] {
		return in, nil, false, err
	}
	return in, v["table"], true, nil
}

// compiled is the plan of the stored table of resource against the running catalogue. A table that names what the catalogue lacks gives a
// closed plan, said once on stderr. Its bytes were measured when it was saved, and are not measured again (checkSavedTable): the stored
// form encoded again may be longer, and a saved table closes no resource for that.
func (j *Judge) compiled(resource string, table any) *Plan {
	p, t, fresh, _ := j.compile(resource, table)
	if !fresh {
		return p
	}
	if p.Closed != "" {
		slog.Warn("closed, no table: "+resource, "error", p.Closed)
	}
	for _, w := range t.Warnings { // a handler that left the code: its rows stay in force, said once, never refused (refused at save)
		if w.Code == WarnUnknownHandler {
			slog.Warn("policy: "+w.Code+": "+resource, "field", w.Field, "detail", w.Detail)
		}
	}
	return p
}

// compile is the plan of the stored table of resource, which it keeps. fresh says the last one kept was another, and then t and err are what the
// check says of the table.
func (j *Judge) compile(resource string, table any) (p *Plan, t DecisionTable, fresh bool, err error) {
	raw, err := json.Marshal(table)
	if err != nil {
		return nil, t, false, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if c, ok := j.seen[resource]; ok && c.raw == string(raw) {
		return c.plan, t, false, nil
	}
	t, err = checkSavedTable(j.cat, resource, raw)
	p = planOf(j.cat, resource, t, err)
	if j.seen == nil {
		j.seen = map[string]compiledTable{}
	}
	j.seen[resource] = compiledTable{string(raw), p}
	return p, t, true, err
}

// PlanOf is the plan of the table raw of resource, checked once: a table the check refuses gives a closed plan with no rows, the faults
// its reason.
func PlanOf(cat App, resource string, raw []byte) *Plan {
	t, err := CheckDecisionTable(cat, resource, raw)
	return planOf(cat, resource, t, err)
}

// seedPlan is the plan of raw, the seed table of resource, with each {"flow": name} in it read as the id of the flow of that name in rd, the
// form a save of it holds (core's declaration reads the flows it made: own). A name no flow has closes the plan, the fault its reason: no
// row is dropped and no name is read as "" (a deny row that matches nothing would widen what is allowed).
func (j *Judge) seedPlan(ctx context.Context, rd model.Reader, resource string, raw []byte) *Plan {
	var doc any
	if err := wirejson.Unmarshal(raw, &doc); err != nil {
		return PlanOf(j.cat, resource, raw) // closed: the check says why
	}
	hooked := model.WithHooked(ctx, &model.Hooked{Reader: rd})
	table, fs, _ := resolveFlowRefs(doc, func(n string) (string, bool) { return j.flowID(hooked, n, true) })
	if err := fs.err(); err != nil {
		return &Plan{res: j.cat.Resources[resource], Closed: resource + ": " + err.Error()}
	}
	b, _ := json.Marshal(table) // what Unmarshal decoded encodes
	return PlanOf(j.cat, resource, b)
}

// planOf is the plan of t, the table of resource as [CheckDecisionTable] gave it with err.
func planOf(cat App, resource string, t DecisionTable, err error) *Plan {
	if err != nil {
		return &Plan{res: cat.Resources[resource], Closed: resource + ": " + err.Error()} // res: a closed plan still names the fields it hides
	}
	return Compile(cat, cat.Resources[resource], t.Table)
}

// answer is the compiled scope of the request, and when it refuses, the row that did. What the request alone decides is refused here; the
// record, stored or given, and the record a write leaves are core's to test against the scope once (admits), and it asks for the row then
// (z0.Explain). writes asks for the fields a patch may change beside the verdict: the
// same Gather of the get that gives the mask gives them, so the rule is judged once.
func (p *Plan) answer(rd model.Reader, in source, req model.Request, cr Credential, writes bool) (model.Verdict, error) {
	return p.answerNaming(rd, in, req, cr, writes, nil)
}

// nameFn says what a refusal by the allow rows may tell its caller of the row it came nearest to ([Judge.name]); nil: nothing.
type nameFn func(w *model.Why, holds func(model.Cond) (bool, error)) error

// answerNaming is answer with name asked of each refusal that [Plan.refuse] makes.
func (p *Plan) answerNaming(rd model.Reader, in source, req model.Request, cr Credential, writes bool, name nameFn) (model.Verdict, error) {
	as, ds, changed, _, err := p.Gather(req, cr)
	if err != nil {
		return model.Deny(), err
	}
	f, all, ok, _ := scopeOf(as, ds, changed)
	var mask map[string]model.Cond
	var w *model.Writes
	if ok {
		gas, gds, err := p.getRows(req, cr, as, ds)
		if err != nil {
			return model.Deny(), err
		}
		mask = p.maskOf(req.Op == model.OpGet, gas, gds)
		if writes {
			w = p.writes(as, gas)
		}
	}
	var hides []string // the table's side of what an audit row keeps no value of: a write carries it to its commit (a read needs none)
	write := req.Op != model.OpGet && req.Op != model.OpList
	if ok && write {
		hides = p.hides()
	}
	shown := func(d model.Verdict) model.Verdict {
		d.Mask, d.Writes, d.Hides, d.HidesKnown = mask, w, hides, write
		return d
	}
	if ok && all {
		return shown(model.Allow()), nil
	}
	if ok { // core tests the record, stored or given, against f once (admits); the judge does not read it again
		d := shown(model.Allow(f))
		d.Told = func(holds func(model.Cond) (bool, error)) (model.Verdict, error) {
			return p.refuse(in, req, cr, holds, holds, name)
		}
		return d, nil
	}
	var holds func(model.Cond) (bool, error)
	hand, inHand := rd.(handReader)
	if req.Op != model.OpRestore && req.Op != model.OpErase { // the Reader lists live records only
		if id := versionlife.Str(req.Old, "id"); p.hand {
			if inHand && req.Old != nil {
				holds = func(c model.Cond) (bool, error) { return hand.HoldsOn(req.Resource, req.Old, c) }
			}
		} else if id != "" {
			holds = onStored(rd, req.Resource, id)
		}
	}
	would := holds // of a create the record it would make, for the re-ask alone: a refusal for who asks tells nothing that a row says of that record
	if inHand && req.Op == model.OpCreate && req.New != nil {
		would = func(c model.Cond) (bool, error) { return hand.HoldsOn(req.Resource, req.New, c) }
	}
	return p.refuse(in, req, cr, holds, would, name)
}

// A handReader judges a condition on a record in hand: the engine's Reader. With one that does not, a create is asked again on no record.
type handReader interface {
	HoldsOn(resource string, rec model.Record, c model.Cond) (bool, error)
}

// mfaACR is the acr_values a challenge asks for when amr `pwd otp mfa` lifts the refusal (OpenID PAPE multi-factor).
const mfaACR = "http://schemas.openid.net/pape/policies/2007/06/multi-factor"

// stepped is the amr of a login with a second factor, what the re-ask tries.
var stepped = []string{"pwd", "otp", "mfa"}

// refuse is the refusal of req (the row and the code, [Plan.refusal]), and the re-ask: a refusal `forbidden` of a token
// whose amr is not empty (a key's is NULL, a client_credentials token's empty) is asked again of the same table, on the same record,
// with one fact changed at a time: amr `pwd otp mfa`, then a login of age 0, then both. The first that allows makes the refusal the 401
// challenge that asks for it; none: the plain 403. The re-ask only reads. A plain 403 by the allow rows is given to name, which says where
// the request fell short. The re-ask judges by would, the refusal and the name by holds: they differ for a create, whose record is not stored.
func (p *Plan) refuse(in source, req model.Request, cr Credential, holds, would func(model.Cond) (bool, error), name nameFn) (model.Verdict, error) {
	d, err := p.refused(in, req, cr, holds, would)
	if w := d.Why; err == nil && name != nil && w != nil && w.Nearable && !w.StepUp {
		err = name(w, holds)
	}
	if err != nil {
		return model.Deny(), err
	}
	return d, nil
}

// refused is the decision of [Plan.refuse] before the row nearest is named.
func (p *Plan) refused(in source, req model.Request, cr Credential, holds, would func(model.Cond) (bool, error)) (model.Verdict, error) {
	row, code, undecided, nearable, err := p.refusal(req, cr, holds)
	if err != nil {
		return model.Deny(), err
	}
	d := in.refuse(row, code)
	d.Why.Undecided, d.Why.Nearable = undecided, nearable
	if code != model.CodeForbidden || len(cr.AMR) == 0 {
		return d, nil
	}
	for _, t := range []struct{ acr, fresh bool }{{true, false}, {false, true}, {true, true}} {
		up := cr
		if t.acr {
			up.AMR = stepped
		}
		if t.fresh {
			up.AuthTime = req.At
		}
		lifts, err := p.allows(req, up, would)
		if err != nil {
			return model.Deny(), err
		}
		if lifts {
			w := d.Why
			w.StepUp, w.MaxAge = true, -1
			if t.acr {
				w.AcrValues = mfaACR
			}
			if t.fresh {
				w.MaxAge = 0
			}
			return d, nil
		}
	}
	return d, nil
}

// allows says the table allows req by cr on the record holds judges (nil: none, a row on the record says nothing). A create that is asked of no record, by the
// probe of a document, is allowed when some record would be, as the probe itself is answered: the control stays, and the write is judged on its own.
// Law: StepUp.challenge_iff_lift
func (p *Plan) allows(req model.Request, cr Credential, holds func(model.Cond) (bool, error)) (bool, error) {
	as, ds, changed, _, err := p.Gather(req, cr)
	if err != nil {
		return false, err
	}
	f, all, ok, _ := scopeOf(as, ds, changed)
	switch {
	case !ok:
		return false, nil
	case all:
		return true, nil
	case holds == nil:
		return req.Op == model.OpCreate && req.New == nil, nil
	}
	return holds(f)
}

// mask is the field mask of the answer of req (draft §6), what a get of the record shows, whatever the operation: a record shows the
// union of the fields of the get's allow rows true on it (every field when one of them lists none), and none outside the get's scope. A
// field's condition is the scope of the get's rows that give it, with its deny rows; a field shown wherever the scope is is left out of the
// mask of a get, whose record is in that scope. as and ds are the rows Gather gave req. The fields are the declared ones and the stamps
// created_by and updated_by.
func (p *Plan) mask(req model.Request, cr Credential, as, ds []match) (map[string]model.Cond, error) {
	as, ds, err := p.getRows(req, cr, as, ds)
	if err != nil {
		return nil, err
	}
	return p.maskOf(req.Op == model.OpGet, as, ds), nil
}

// getRows are the allow and the deny rows of the get that shows what req shows: as and ds for a get, else Gather of the get.
func (p *Plan) getRows(req model.Request, cr Credential, as, ds []match) (gas, gds []match, err error) {
	if req.Op == model.OpGet {
		return as, ds, nil
	}
	g := req // a list and a write show what a get would
	g.Op, g.Action, g.Old, g.New, g.Writers, g.IncludeDeleted = model.OpGet, "", nil, nil, nil, false
	gas, gds, _, _, err = p.Gather(g, cr)
	return gas, gds, err
}

// writes is what a patch of a record may change, from the rows of the patch and of the get that shows it: for each field a patch body may
// name (Field.Patchable) the union of the patch's allow rows that give it (a field no row limits is in no group), and where a true allow
// row of each lists no fields. A field the get hides is the mask's to leave out. Nothing is judged again: these are the conditions of the
// one Gather, so the rule costs no extra call and a condition that reads data at most one read per record, through the probe's memo.
func (p *Plan) writes(as, gas []match) *model.Writes {
	w := &model.Writes{}
	at := map[string]int{} // the rows that give a field, by identity: fields they give alike share one group
	for _, f := range p.res.Fields {
		if !f.Patchable() { // no list names it: a patch body cannot
			continue
		}
		by := givers(as, f.Name)
		c, always := union(by) // no row gives it: the empty Any, on no record
		if always {
			continue
		}
		key := ""
		for _, m := range by {
			key += fmt.Sprintf("%p ", m.row)
		}
		i, seen := at[key]
		if !seen {
			i = len(w.Gives)
			at[key] = i
			w.Gives = append(w.Gives, model.Gives{When: c})
		}
		w.Gives[i].Fields = append(w.Gives[i].Fields, f.Name)
	}
	free := func(ms []match) []match {
		return slices.DeleteFunc(slices.Clone(ms), func(m match) bool { return m.row.then.HasFields })
	}
	w.Free = model.CondAny() // a side with no row that lists none: never free
	if pf, gf := free(as), free(gas); len(pf) > 0 && len(gf) > 0 {
		var cs []model.Cond
		for _, side := range [][]match{pf, gf} {
			if c, always := union(side); !always {
				cs = append(cs, c)
			}
		}
		w.Free = model.CondAll(cs...)
	}
	return w
}

// maskOf is the field mask of the get whose rows are as and ds ([Plan.mask]).
func (p *Plan) maskOf(get bool, as, ds []match) map[string]model.Cond {
	var out map[string]model.Cond
	for _, name := range p.maskNames() {
		by := givers(as, name)
		if get && len(by) == len(as) {
			continue
		}
		c, all, ok, _ := scopeOf(by, ds, nil)
		switch {
		case all:
			continue
		case !ok:
			c = model.CondAny()
		}
		if out == nil {
			out = map[string]model.Cond{}
		}
		out[name] = c
	}
	return out
}

// hides are the fields some allow row of a get or a list with a list of fields leaves out, sorted: the union over the table, no actor's own
// mask. Only a row's test of the action counts; every other part of its condition may hold for some reader, so the row counts whatever it
// names ($actor.id, a field of the record, a fact): nothing is folded to NULL. A closed plan shows no field, so it hides every one, and so does a
// table that no row reads: one that lets some write and nobody read.
// Law: MaskWrite.off_the_table_is_the_record
func (p *Plan) hides() []string {
	if p.Closed != "" || !p.readable() {
		return slices.Sorted(slices.Values(p.maskNames()))
	}
	out := map[string]bool{}
	for i := range p.rows {
		r := &p.rows[i]
		if r.then.Effect == deny || !r.then.HasFields || !mayRead(r.when) {
			continue
		}
		for _, name := range p.maskNames() {
			if !slices.Contains(r.then.Fields, name) {
				out[name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(out))
}

// readable says some allow row of the table may match a get or a list.
func (p *Plan) readable() bool {
	for i := range p.rows {
		if r := &p.rows[i]; r.then.Effect != deny && mayRead(r.when) {
			return true
		}
	}
	return false
}

// mayRead says a row of condition when may match a get or a list: its tests of $request.action leave one of them open (nil: every request).
func mayRead(when *condition.Node) bool {
	for _, a := range []string{string(model.OpGet), string(model.OpList)} {
		if t, _ := actionIs(when, a); t {
			return true
		}
	}
	return false
}

// actionIs says whether n may be true and may be false when the action is a and every other test is unknown (a nil n is true).
func actionIs(n *condition.Node, a string) (mayTrue, mayFalse bool) {
	return namesAre(n, map[string]string{"$request.action": a})
}

// namesAre says whether n may be true and may be false when each field that is a key of is holds its string there, all at once, and every
// other test is unknown (a nil n is true). A null equals no string.
func namesAre(n *condition.Node, is map[string]string) (mayTrue, mayFalse bool) {
	switch {
	case n == nil:
		return true, false
	case n.Op == model.All:
		mayTrue = true
		for i := range n.Subs {
			t, f := namesAre(&n.Subs[i], is)
			mayTrue, mayFalse = mayTrue && t, mayFalse || f
		}
		return mayTrue, mayFalse
	case n.Op == model.Any:
		mayFalse = true
		for i := range n.Subs {
			t, f := namesAre(&n.Subs[i], is)
			mayTrue, mayFalse = mayTrue || t, mayFalse && f
		}
		return mayTrue, mayFalse
	case n.Op == model.Not:
		t, f := namesAre(&n.Subs[0], is)
		return f, t
	}
	a, known := is[n.Field]
	if !known {
		return true, true
	}
	var in bool
	for _, v := range n.Vals {
		if v.Kind == condition.Nil {
			continue // of an eq or a ne alone, which are never NULL on it
		}
		if v.Kind != condition.Literal || !v.Str {
			return true, true // not a string literal: unknown
		}
		in = in || v.Text == a
	}
	switch n.Op {
	case model.Eq, model.In:
		return in, !in
	case model.Ne, model.NotIn:
		return !in, in
	}
	return true, true
}

// maskNames are the fields a mask may hide: the stamps created_by and updated_by, and the declared fields.
func (p *Plan) maskNames() []string {
	names := []string{"created_by", "updated_by"}
	for _, f := range p.res.Fields {
		names = append(names, f.Name)
	}
	return names
}

// givers are the allow rows of as that give the field name: those that list it, and those that list none.
func givers(as []match, name string) []match {
	return slices.DeleteFunc(slices.Clone(as), func(m match) bool {
		return m.row.then.HasFields && !slices.Contains(m.row.then.Fields, name)
	})
}

// refusal names the row that refused, in the order of the table: a deny row that is true; else one that cannot be judged; else, when no
// allow row is true, one of them that cannot be judged; else the default. A row on the record is judged by holds (nil: no record).
// undecided says no row decided: a row could not be judged, or no allow row is true and no deny row is (the default). nearable says no deny
// row fired or could not be judged, whatever the allow rows said (whether one is true may rest on a field the caller cannot see, and the
// wire says "default" either way): the answer may name the allow row nearest ([Plan.nearest]).
func (p *Plan) refusal(req model.Request, cr Credential, holds func(model.Cond) (bool, error)) (row model.RowName, code string, undecided, nearable bool, err error) {
	as, ds, _, _, err := p.Gather(req, cr)
	if err != nil {
		return row, "", false, false, err
	}
	judged := judging(holds)
	var unknown *planRow
	for _, m := range ds {
		v, err := judged(m)
		if err != nil || v == model.TriTrue {
			return m.row.name(), model.CodeForbidden, false, false, err
		}
		if v == model.TriUnknown && unknown == nil {
			unknown = m.row
		}
	}
	if unknown != nil {
		return unknown.name(), model.CodeUndetermined, true, false, nil
	}
	for _, m := range as {
		v, err := judged(m)
		if err != nil || v == model.TriTrue { // an allow row is true: what refuses is the fields it gives, or the new record
			return defaultRow, model.CodeForbidden, false, true, err
		}
		if v == model.TriUnknown && unknown == nil {
			unknown = m.row
		}
	}
	if unknown != nil {
		return unknown.name(), model.CodeUndetermined, true, true, nil
	}
	return defaultRow, model.CodeForbidden, true, true, nil
}

// judging is what a row that may hold is on the record holds judges: a row with no condition is true, a constant is itself, else the
// record is asked (holds nil: nothing to judge it on, it says nothing).
func judging(holds func(model.Cond) (bool, error)) func(match) (model.Tri, error) {
	return func(m match) (model.Tri, error) {
		if m.row.when == nil {
			return model.TriTrue, nil
		}
		if v, ok := model.ConstOf(m.f); ok {
			return v, nil
		}
		if holds == nil {
			return model.TriFalse, nil
		}
		return triOn(holds, m.f)
	}
}

// firstAllow is the first allow row, in the order of the table, that is true on the record holds judges.
func (p *Plan) firstAllow(req model.Request, cr Credential, holds func(model.Cond) (bool, error)) (row model.RowName, err error) {
	as, _, _, _, err := p.Gather(req, cr)
	if err != nil {
		return row, err
	}
	judged := judging(holds)
	for _, m := range as {
		if v, err := judged(m); err != nil || v == model.TriTrue {
			return m.row.name(), err
		}
	}
	return row, nil
}

// shut are the resources of the app that are closed, each with the reason: "" when no table is in force, else why the running catalogue cannot
// read the one that is (it names a field a release took away, say). It compiles each table in force.
func (j *Judge) shut(rd model.Reader) (map[string]string, error) {
	out := map[string]string{}
	for name := range j.cat.Resources {
		_, p, err := j.inForce(rd, name)
		switch {
		case err != nil:
			return nil, err
		case p == nil:
			out[name] = ""
		case p.Closed != "":
			out[name] = p.Closed
		}
	}
	return out, nil
}
