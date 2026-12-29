// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed" // the seed tables
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
	"github.com/agentum-cloud/z0/internal/wirejson"
)

// seedTables are the first permission tables of core's own resources (the decision tables, the flows and their runs, the approvals, the outbox:
// the file names each); their row for the owners reads $actor.owner, so they name no id.
//
//go:embed seeds/decisions.json
var seedTables []byte

// Start compiles every permission table in force, so that one the deploy made invalid is said at start and not at its first request. It
// returns the resources that are closed, each with the reason ([Judge.shut]). It runs after [Judge.Declare].
func (j *Judge) Start(tx model.Tx) (map[string]string, error) {
	return j.shut(engine.NewHandle(context.Background(), tx, j.cat.Resources, model.Stamp{}).Reader())
}

// OwnerSet is the declared set in its one stored form: each id trimmed, the empty ones dropped, sorted, with no duplicate. Core alone keeps
// an id as given; a module that keys its users by a normalized form gives the normalized keys.
func OwnerSet(ids []string) []string {
	var out []string
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Declare is the owner declaration of the start, all of it in tx. It reads the names and decisions before its first write.
// A first install puts the platform's tables in force. On a later start a module gets its own tables only for new resources.
// A new set of owners also gets core's tables. The lookup of an owner's id is judged by the platform's tables, never
// those the departing owners may have edited. A set declared before makes no new row. Last says whether it is the newest.
// The caller asks the Needs of [Judge.Asks] before it commits.
// Law: FirstRules.others_write_none
func (j *Judge) Declare(ctx context.Context, tx model.Tx, owners []string, peers map[string]model.Resource, resolve func(ctx context.Context, key string) (string, error)) (inserted, last bool, err error) {
	if db, ok := tx.(registry); ok && db.Protected() {
		slots, e := db.PlatformFlows()
		if e != nil {
			return false, false, e
		}
		j.bound = j.BoundFlows(slots)
	}
	j.waiting = nil // a transaction that runs again finds them anew
	if j.met, err = j.meet(tx); err != nil {
		return false, false, err
	}
	if inserted, last, err = j.declare(ctx, tx, owners, peers, resolve); err != nil {
		return inserted, last, err
	}
	// every resource served, those with no table and the application's own too: one left out would be new to a later start, closed on purpose or not
	// Law: FirstRules.known_only_opened_opens
	return inserted, last, tx.Know(j.met.missing)
}

// declare is [Judge.Declare] between the reads and the names it keeps.
func (j *Judge) declare(ctx context.Context, tx model.Tx, owners []string, peers map[string]model.Resource, resolve func(ctx context.Context, key string) (string, error)) (inserted, last bool, err error) {
	install := j.met.install
	by := model.Stamp{At: model.AtFrom(ctx)}
	var ids map[string]string // the flows the seed mints at the first install, by name
	if len(owners) == 0 {
		if !install {
			return false, false, j.patchSeed(ctx, tx, peers, by)
		}
		slog.Warn("policy: no owner (Z0_OWNER, <app> init --owner): nobody may change the decision tables, and a resource with none is closed")
		if ids, err = j.mintFlows(ctx, tx, peers, by); err != nil {
			return false, false, err
		}
		if err = j.putTables(ctx, tx, peers, j.seed, by, seedReason); err != nil {
			return false, false, err
		}
		if err = j.putFlows(ctx, tx, peers, ids, resourcesOf(j.seed), by); err != nil {
			return false, false, err
		}
		return false, false, nil
	}
	list, key := ownersKey(owners)
	row := model.OwnerRow{ID: model.NewID(), Owners: list, OwnersKey: key, RequestID: model.RequestIDFrom(ctx)}
	if inserted, last, err = tx.DeclareOwners(row); err != nil || !inserted {
		if err == nil && !install {
			err = j.patchSeed(ctx, tx, peers, by)
		}
		j.met.emptied = install
		return false, last, err
	}
	j.met.owners = owners
	reason := declaredReason(row.OwnersKey, row.RequestID)
	own, core, err := j.handed()
	if err != nil {
		return false, false, err
	}
	if install { // the flows of the seed are made before the tables, which may name them
		if ids, err = j.mintFlows(ctx, tx, peers, by); err != nil {
			return false, false, err
		}
	} else { // a hand-over: a seed flow the owners renamed, or a release added, is there again before a table or the resolve reads its name
		if err := j.patchFlows(ctx, tx, peers, by); err != nil {
			return false, false, err
		}
	}
	if err := j.putTables(ctx, tx, peers, own, by, reason); err != nil {
		return false, false, err
	}
	if resolve != nil { // else the set in force is the keys as given
		rctx := context.WithValue(ctx, activatingKey{}, shipped(resourcesOf(j.seed))) // only the tables of the platform
		ids := make([]string, 0, len(owners))
		for _, k := range owners {
			id, err := resolve(rctx, k)
			if err == nil && id == "" {
				err = errors.New("the lookup answered no id")
			}
			if err != nil {
				return false, false, fmt.Errorf("policy: the owner %s: %w", k, err)
			}
			ids = append(ids, id)
		}
		named, err := json.Marshal(OwnerSet(ids))
		if err != nil {
			return false, false, err
		}
		// the set in force is these ids, never its addresses again (G-O1)
		if err = tx.ResolveOwners(row.ID, string(named)); err != nil { //mutant:equivalent drop-cond a failed UPDATE aborts the transaction: the next statement fails 25P02 and the declaration with it
			return false, false, err //mutant:equivalent negate-bool the error is returned with it, and the caller fails on the error, whatever the flags say
		}
	}
	if err := j.putTables(ctx, tx, peers, core, by, reason); err != nil {
		return false, false, err
	}
	if install {
		if err := j.putFlows(ctx, tx, peers, ids, resourcesOf(slices.Concat(own, core)), by); err != nil {
			return false, false, err
		}
	} else {
		if err := cancelRequests(ctx, tx, peers, by); err != nil {
			return false, false, err
		}
		if err := j.patchSeed(ctx, tx, peers, by); err != nil {
			return false, false, err
		}
	}
	return true, true, nil
}

// ownersKey is the stored form of a set of owners ([OwnerSet]), and the key by which a set that was declared is known again.
func ownersKey(owners []string) (list, key string) {
	b, _ := json.Marshal(owners) // a list of texts encodes
	sum := sha256.Sum256(b)
	return string(b), hex.EncodeToString(sum[:])
}

// handed gives the tables put in force for a new set of owners. Only the first install takes the modules' tables too.
// A test fixture can stand in for a table of core. No module may supply such a table.
// Law: FirstRules.handover_core_alone
func (j *Judge) handed() (own, core []seedTable, err error) {
	core, err = parseSeed(seedTables)
	if err != nil {
		return nil, nil, err
	}
	for _, t := range j.seed {
		i := slices.IndexFunc(core, func(c seedTable) bool { return t.isTable() && c.Resource == t.Resource })
		if i >= 0 {
			core[i] = t
		} else if j.met.install {
			own = append(own, t)
		}
	}
	return own, core, nil
}

// cancelRequests cancels each open approval request of core's own resource (a hand-over: the votes were given to the owners that are gone),
// a page at a time, by the action cancel (the Strict edge open to cancelled), so a run that cites one is refused. The query holds the open
// ones only; each cancelled drops out of it, and the next page starts after the last one read.
// Law: ApprovalRequest.declare_voids_requests
func cancelRequests(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) error {
	const page = 200
	q := model.Query{
		Filters:   []model.Where{{Field: "status", Type: model.String, Cmp: model.Eq, Value: model.RequestOpen}},
		SortField: "created_at", SortType: model.Time, Limit: page,
	}
	for {
		rows, err := tx.List(model.ResApprovalRequest, q)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if _, err := seedHandle(ctx, tx, peers, by).Action(model.ResApprovalRequest, versionlife.Str(r, "id"), model.ActionCancel, nil); err != nil {
				return fmt.Errorf("policy: cancel of an approval request: %w", err)
			}
		}
		if len(rows) < page {
			return nil
		}
		last := rows[len(rows)-1]
		q.After = &model.Position{Value: last["created_at"], ID: versionlife.Str(last, "id")}
	}
}

// resourcesOf is the first tables by resource.
func resourcesOf(tables []seedTable) map[string]seedTable {
	out := map[string]seedTable{}
	for _, t := range tables {
		if t.isTable() {
			out[t.Resource] = t
		}
	}
	return out
}

// seedHandle is a fresh [engine.SeedDirect] Handle for one write of the declaration (a Handle writes a record once). Its outer request is the
// declaration's own: a create of a decision.
func seedHandle(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) *engine.Handle {
	return engine.SeedDirect(ctx, tx, peers, by, model.Request{Resource: model.ResDecision, Op: model.OpCreate})
}

// seedTable is one whole table or one flow of the platform.
type seedTable struct {
	module     string
	Name       string          `json:"name"`
	Title      string          `json:"title"` // of a flow: what a person calls it
	Resource   string          `json:"resource"`
	Table      json.RawMessage `json:"table"`
	Definition json.RawMessage `json:"definition"`
}

func (t seedTable) isTable() bool { return t.Definition == nil }

// The reason of an older version names the extra rows that a start added to the module's table.
const addedBy = "; rows added by the seed "

// A new resource of an installed module does not make the module new.
func (j *Judge) newModule(module string) bool {
	seen := false
	for resource, owner := range j.declares {
		if owner == module {
			if !j.isNew(resource) {
				return false
			}
			seen = true
		}
	}
	return seen
}

// mintFlows makes each flow of the modules' documents, with its name and its title alone, before any table: a table of the same start may name it, and
// a protected start fills each slot without a live binding.
func (j *Judge) mintFlows(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) (map[string]string, error) {
	ids := map[string]string{}
	for _, t := range j.seed {
		if t.Definition == nil {
			continue
		}
		if j.bound[t.Name] != "" {
			continue
		}
		fields := flowOf(t)
		if !j.met.install {
			if j.bound == nil && !j.newModule(t.module) {
				continue // patchFlow offers the draft by name
			}
			// A namesake is never evidence of a binding. Leave its name alone.
			rows, err := tx.List(model.ResFlow, eqQuery("name", t.Name))
			if err != nil {
				return nil, err
			}
			if len(rows) > 0 {
				if j.bound == nil {
					continue
				}
				fields["name"] = "platform_" + strings.ReplaceAll(model.NewID(), "-", "")
			}
		}
		f, err := seedHandle(ctx, tx, peers, by).Create(model.ResFlow, fields)
		if err != nil {
			return nil, fmt.Errorf("policy: the seed flow %s: %w", t.Name, err)
		}
		ids[t.Name] = versionlife.Str(f, "id")
		if err := j.bind(tx, t, ids[t.Name]); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// putFlows saves a draft for each flow in ids. Only a new module can put it in force,
// and only if this start put every table it calls in force.
func (j *Judge) putFlows(ctx context.Context, tx model.Tx, peers map[string]model.Resource, ids map[string]string, have map[string]seedTable, by model.Stamp) error {
	for _, t := range j.seed {
		if ids[t.Name] == "" || t.Definition == nil {
			continue
		}
		var def any
		if err := wirejson.Unmarshal(t.Definition, &def); err != nil {
			return err
		}
		v, err := seedHandle(ctx, tx, peers, by).Create(model.ResFlowVersion, map[string]any{"flow_id": ids[t.Name], "definition": def})
		if err != nil {
			return fmt.Errorf("policy: the seed flow %s: %w", t.Name, err)
		}
		_, called, err := j.checkFlow(ctx, tx, peers, by, def)
		ready := err == nil && (j.met.install || j.newModule(t.module))
		for _, r := range called {
			_, ok := have[r]
			ready = ready && ok
		}
		if !ready { // a later slot or a missing table
			none, err := tableless(tx, called)
			if err != nil {
				return err
			}
			if err := j.wait(tx, t, model.Record{"id": ids[t.Name]}, versionlife.Str(v, "id"), none); err != nil {
				return err
			}
			continue
		}
		if _, err := seedHandle(ctx, tx, peers, by).Action(model.ResFlow, ids[t.Name], model.ActionActivate, map[string]any{"active_version_id": versionlife.Str(v, "id")}); err != nil {
			return fmt.Errorf("policy: the seed flow %s: %w", t.Name, err)
		}
	}
	return nil
}

// seedCtx is ctx as the hook of a save has it, with the reader of tx: the declaration's own checks (the flow Hook's, the names of flows) read
// the records the start has just written.
func seedCtx(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) context.Context {
	return model.WithHooked(ctx, &model.Hooked{Reader: engine.NewHandle(ctx, tx, peers, by).Reader()})
}

// checkFlow is the flow Hook's own check of a seed definition, as core's declaration asks it and with nothing saved: the form its version
// would hold and the resources it calls. An error is what the save would refuse; with no flow engine ([Options.SeedFlow]) there is none to ask.
func (j *Judge) checkFlow(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp, def any) (stored any, calls []string, err error) {
	if j.flowCalls == nil {
		return nil, nil, errors.New("no flow engine")
	}
	step := model.WithStep(ctx, true)
	req := model.MarkStep(step, model.Request{Resource: model.ResFlowVersion, Op: model.OpCreate, At: model.AtFrom(ctx), Outer: &model.Request{Resource: model.ResDecision, Op: model.OpCreate}})
	return j.flowCalls(seedCtx(step, tx, peers, by), req, def)
}

// patchSeed offers each later table and flow of the platform as a draft if it changed. The version in force is never touched,
// a table that carries extra rows is not offered without them,
// and a deleted draft can be offered again at the next start. A flow is found by its binding on two logins
// and by name on one. The flows go first: a table may name one. An entry whose check or save is
// refused (a table it names that the owners renamed or deleted) is logged and skipped: the owners' data never stops a later start. The one
// error it has is of a first table ([Judge.openNew]), which goes in force between the two.
func (j *Judge) patchSeed(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) error {
	if err := j.patchFlows(ctx, tx, peers, by); err != nil {
		return err
	}
	if err := j.openNew(ctx, tx, peers, by); err != nil {
		return err
	}
	if len(j.met.minted) > 0 {
		have := map[string]seedTable{}
		for _, o := range j.met.opened {
			have[o.resource] = seedTable{}
		}
		if err := j.putFlows(ctx, tx, peers, j.met.minted, have, by); err != nil {
			return err
		}
	}
	j.patchTables(ctx, tx, peers, by) // it finds the versions openNew put in force, and writes nothing of them
	return nil
}

// flowOf is the flow that a seed entry makes: its name, and its title where the entry gives one.
func flowOf(t seedTable) map[string]any {
	f := map[string]any{"name": t.Name}
	if t.Title != "" {
		f["title"] = t.Title
	}
	return f
}

// patchFlows is the first pass of patchSeed: each flow of the seed whose name no live flow has (the owners renamed it, a release added it) is
// made again, with a draft. A hand-over runs it before the tables and the resolve, so a seed table that names the flow finds it and the owners'
// renames never block the declaration; its patchSeed at the end runs it again, which finds each flow and its version and writes nothing.
// Law: Kinds.handover_ignores_edits
func (j *Judge) patchFlows(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) error {
	if j.met.minted == nil {
		var err error
		if j.met.minted, err = j.mintFlows(ctx, tx, peers, by); err != nil {
			return err
		}
	}
	for _, t := range j.seed {
		if t.Definition == nil {
			continue
		}
		if j.met.minted[t.Name] != "" {
			continue
		}
		if err := j.patchFlow(ctx, tx, peers, by, t); err != nil { // the owners' data never stops a later start: the entry is skipped and said
			slog.Warn("policy: a later seed entry is not offered", "entry", t.Name, "error", err)
		}
	}
	return nil
}

// patchTables is the second pass of patchSeed, after the flows.
func (j *Judge) patchTables(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) {
	tables := j.seed
	// A later platform table is offered like a module update. A fixture
	// replacing the table still takes precedence. Never install it here.
	const res = model.ResFlowVersion
	if _, replaced := resourcesOf(tables)[res]; !replaced && slices.ContainsFunc(peers[res].Reads, func(q model.ReadOp) bool { return q.Name == "requirements" }) {
		core, err := parseSeed(seedTables)
		if err == nil {
			tables = append(slices.Clone(tables), resourcesOf(core)[res])
		}
	}
	for _, t := range tables {
		if !t.isTable() {
			continue
		}
		if err := j.patchTable(ctx, tx, peers, by, t); err != nil {
			slog.Warn("policy: a later seed entry is not offered", "entry", t.Name, "error", err)
		}
	}
}

func (j *Judge) patchFlow(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp, t seedTable) error {
	var def any
	if err := wirejson.Unmarshal(t.Definition, &def); err != nil {
		return err
	}
	q := eqQuery("name", t.Name)
	if j.bound != nil {
		q = eqQuery("id", j.bound[t.Name])
	}
	rows, err := tx.List(model.ResFlow, q)
	if err != nil {
		return err
	}
	var f model.Record
	if len(rows) == 1 {
		f = rows[0]
	} else if j.bound != nil {
		return fmt.Errorf("bound flow %s is missing", t.Name)
	} else if f, err = seedHandle(ctx, tx, peers, by).Create(model.ResFlow, flowOf(t)); err != nil {
		return fmt.Errorf("policy: the seed flow %s: %w", t.Name, err)
	}
	stored, called, err := j.checkFlow(ctx, tx, peers, by, def)
	wait := func(id string) error {
		var none []string
		if versionlife.Str(f, "active_version_id") == "" { // with a version in force nothing it calls kept it out
			var err error
			if none, err = tableless(tx, called); err != nil {
				return err
			}
		}
		return j.wait(tx, t, f, id, none)
	}
	if err == nil { // an error is the save's to tell
		if had, waits, err := heldVersion(tx, model.ResFlowVersion, "flow_id", f, "definition", stored); had != "" || err != nil {
			if waits {
				return wait(had)
			}
			return err
		}
	}
	v, err := seedHandle(ctx, tx, peers, by).Create(model.ResFlowVersion, map[string]any{"flow_id": versionlife.Str(f, "id"), "definition": def})
	if err != nil {
		return fmt.Errorf("policy: the seed flow %s: %w", t.Name, err)
	}
	return wait(versionlife.Str(v, "id"))
}

// waitingSeed is an entry of the seed whose version (id, of parent: the decision of a table, or a flow) waits: it is newer than the version in
// force (active), or none is.
type waitingSeed struct {
	t                  seedTable
	parent, id, active string
	tableless          []string // the resources a flow with no version in force calls that have no table in force: why the start left it out
	ownerless          bool     // no set of owners was ever declared: nobody can activate it
}

// wait keeps, for [Judge.Say], that the version id of parent holds what the entry t of the seed says and waits.
func (j *Judge) wait(tx model.Tx, t seedTable, parent model.Record, id string, tableless []string) error {
	if slices.ContainsFunc(j.waiting, func(w waitingSeed) bool { return w.id == id }) { // a hand-over passes over the flows twice
		return nil
	}
	owners, err := tx.OwnerIDs()
	j.waiting = append(j.waiting, waitingSeed{t, versionlife.Str(parent, "id"), id, versionlife.Str(parent, "active_version_id"), tableless, owners == ""})
	return err
}

// Say logs the result of the start and the versions that wait for an owner. The caller asks after the commit:
// a transaction that runs again could name a version that is not there.
func (j *Judge) Say() {
	j.met.say()
	for _, w := range j.waiting {
		what, name, isTable := "flow", w.t.Name, w.t.isTable()
		if isTable {
			what, name = "table", w.t.Resource
		}
		now := "the older version in force still holds"
		if w.active == "" {
			now = "no version is in force, so a table is closed and a flow does not run"
		}
		cure := "While you develop, make the database again; else an owner activates the version"
		says := []any{what, name, "id", w.parent, "version", w.id, "in_force", w.active}
		if isTable && w.active != "" {
			cure = "This is z0's table. Activating it replaces yours in full. Compare the two first, or do nothing to keep yours"
		} else if isTable {
			cure += ", if the resource is to be open"
		}
		if len(w.tableless) > 0 {
			cure = "The flow calls what has no table in force (" + strings.Join(w.tableless, ", ") + "): put a table of each in force, then an owner activates the version"
		}
		if w.ownerless {
			cure += ". No owner is declared yet: <app> init --owner OWNER"
		}
		slog.Warn("policy: a version from z0 is saved and is NOT in force: "+now+". "+cure, says...)
	}
}

// tableless is the resources among called whose permission table has no version in force, sorted.
func tableless(tx model.Tx, called []string) (none []string, err error) {
	for _, r := range slices.Compact(slices.Sorted(slices.Values(called))) {
		ds, err := tx.List(model.ResDecision, eqQuery("resource", r))
		if err != nil {
			return nil, err
		}
		if len(ds) == 0 || versionlife.Str(ds[0], "active_version_id") == "" {
			none = append(none, r)
		}
	}
	return none, nil
}

// addedRows looks back past edits, which have reasons of their own. Even a
// deleted version can be the only one that says where the rows came from.
func addedRows(tx model.Tx, decision string) (bool, error) {
	q := eqQuery("decision_id", decision)
	q.Limit, q.IncludeDeleted, q.Desc = 100, true, true
	for {
		vs, err := tx.List(model.ResDecisionVersion, q)
		if err != nil || len(vs) == 0 {
			return false, err
		}
		for _, v := range vs {
			if strings.Contains(versionlife.Str(v, "reason"), addedBy) {
				return true, nil
			}
		}
		last := vs[len(vs)-1]
		q.After = &model.Position{Value: last["created_at"], ID: versionlife.Str(last, "id")}
	}
}

func (j *Judge) patchTable(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp, t seedTable) error {
	const reason = "offered by the start: the table of z0"
	ds, err := tx.List(model.ResDecision, eqQuery("resource", t.Resource))
	if err != nil {
		return err
	}
	if t.Resource == model.ResFlowVersion && len(ds) == 0 {
		return nil // no existing platform table to update
	}
	var d model.Record // the decision of the resource, nil when it has none
	if len(ds) == 1 {
		d = ds[0]
		if id := versionlife.Str(d, "active_version_id"); id != "" {
			v, ok, err := tx.Get(model.ResDecisionVersion, id)
			if err != nil {
				return err
			}
			if !ok || v["decision_id"] != d["id"] || strings.Contains(versionlife.Str(v, "reason"), addedBy) {
				return nil // the active version cannot be read, or a plain table would take away added rows
			}
		}
		var doc any
		if err := wirejson.Unmarshal(t.Table, &doc); err != nil {
			return err
		}
		stored, fs, _ := resolveFlowRefs(doc, func(n string) (string, bool) { return j.flowID(seedCtx(ctx, tx, peers, by), n, true) })
		var had string
		if fs.err() == nil { // a fault is the save's to tell
			var waits bool
			had, waits, err = heldVersion(tx, model.ResDecisionVersion, "decision_id", d, "table", stored)
			if err != nil || had != "" && !waits {
				return err
			}
		}
		if added, err := addedRows(tx, versionlife.Str(d, "id")); added || err != nil {
			return err
		}
		if had != "" {
			return j.wait(tx, t, d, had, nil)
		}
	}
	v, err := saveVersion(ctx, tx, peers, t, d, by, reason)
	if err != nil {
		return fmt.Errorf("policy: the seed table of %s: %w", t.Resource, err)
	}
	if d == nil {
		d = model.Record{"id": v["decision_id"]}
	}
	return j.wait(tx, t, d, versionlife.Str(v, "id"), nil)
}

// heldVersion is the newest version of parent (its id under key) that holds want in field, among the newest 500 live ones, "" when none does: a
// version the seed made lately is within the cap, whatever the number of versions the owners made before it. waits says it is newer than the one in
// force, or that none is.
func heldVersion(tx model.Tx, resource, key string, parent model.Record, field string, want any) (id string, waits bool, err error) {
	q := eqQuery(key, versionlife.Str(parent, "id"))
	q.Limit, q.Desc = 500, true
	vs, err := tx.List(resource, q)
	waits = true
	for _, v := range vs { // the newest first
		id = versionlife.Str(v, "id")
		waits = waits && id != versionlife.Str(parent, "active_version_id")
		if versionlife.SameJSON(v[field], want) {
			return id, waits, nil
		}
	}
	return "", false, err
}

// Newest is the newest version of the table of resource when it is not the one in force, so that it waits for an owner; "" is none.
func (j *Judge) Newest(tx model.Tx, resource string) (string, error) {
	ds, err := tx.List(model.ResDecision, eqQuery("resource", resource))
	if err != nil || len(ds) == 0 {
		return "", err
	}
	q := eqQuery("decision_id", versionlife.Str(ds[0], "id"))
	q.Desc = true
	vs, err := tx.List(model.ResDecisionVersion, q)
	if err != nil || len(vs) == 0 || vs[0]["id"] == ds[0]["active_version_id"] {
		return "", err
	}
	return versionlife.Str(vs[0], "id"), nil
}

// parseSeed is the entries of doc, a JSON array in the form of seeds/decisions.json.
func parseSeed(doc []byte) ([]seedTable, error) {
	var tables []seedTable
	if err := wirejson.UnmarshalStrict(doc, &tables); err != nil { // as the table reader reads: a member given twice refused, the names exact
		return nil, fmt.Errorf("policy: the seed tables: %w", err)
	}
	return tables, nil
}

// SeedDoc is one module's first tables and flows. Only a test fixture has no module.
type SeedDoc struct {
	Module string
	JSON   []byte
	OfZ0   bool // excludes fixtures from the comparison with the release in [Judge.Notes]
}

// CheckSeeds checks the shape of each document and uniqueness across modules. [CheckRules] checks each module's bounds.
func CheckSeeds(docs []SeedDoc) error {
	_, err := seedOf(docs)
	return err
}

func seedOf(docs []SeedDoc) ([]seedTable, error) {
	// Tests of the judge substitute a fixture for a module's table.
	fixture := map[string]bool{}
	for _, doc := range docs {
		if doc.Module == "" && !doc.OfZ0 {
			entries, _ := parseSeed(doc.JSON)
			for _, t := range entries {
				if t.isTable() {
					fixture[t.Resource] = true
				}
			}
		}
	}
	core, err := parseSeed(seedTables)
	if err != nil {
		return nil, err
	}
	reserved := resourcesOf(core)
	type entry struct{ name, at string }
	byResource, byName, byFlow := map[string]entry{}, map[string]entry{}, map[string]entry{}
	var all []seedTable
	for i, doc := range docs {
		tables, err := parseSeed(doc.JSON)
		if err != nil {
			return nil, fmt.Errorf("Rules %d: %w", i+1, err)
		}
		for k, t := range tables {
			e := entry{name: t.Name, at: fmt.Sprintf("Rules %d, entry %d", i+1, k+1)}
			if t.Definition != nil {
				if t.Name == "" || t.Resource != "" || t.Table != nil || !bytes.HasPrefix(bytes.TrimSpace(t.Definition), []byte("{")) {
					return nil, fmt.Errorf("%s: a flow has a name and a definition, not name %q resource %q", e.at, t.Name, t.Resource)
				}
				if first, ok := byFlow[t.Name]; ok {
					return nil, fmt.Errorf("the flow %q is given twice, by %s and by %s", t.Name, first.at, e.at)
				}
				byFlow[t.Name] = e
				t.module = doc.Module
				all = append(all, t)
				continue
			}
			if t.Title != "" {
				return nil, fmt.Errorf("%s: only a flow has a title here, not name %q", e.at, t.Name)
			}
			if t.Name == "" || t.Resource == "" || !bytes.HasPrefix(bytes.TrimSpace(t.Table), []byte("{")) {
				return nil, fmt.Errorf("%s: each table has a name and a resource of its own and a table object, not name %q resource %q", e.at, t.Name, t.Resource)
			}
			if _, ok := reserved[t.Resource]; ok && (doc.OfZ0 || doc.Module != "") {
				return nil, fmt.Errorf("%s: %q is a resource of core, which gives its own table", e.at, t.Resource)
			}
			if doc.Module != "" && fixture[t.Resource] {
				continue
			}
			if first, ok := byResource[t.Resource]; ok {
				return nil, fmt.Errorf("the resource %q is seeded twice, by %q (%s) and by %q (%s)", t.Resource, first.name, first.at, e.name, e.at)
			}
			byResource[t.Resource] = e
			if first, ok := byName[t.Name]; ok {
				return nil, fmt.Errorf("the name %q is given twice, by the entry of resource %q (%s) and by that of %q (%s)", t.Name, first.name, first.at, t.Resource, e.at)
			}
			byName[t.Name] = entry{name: t.Resource, at: e.at}
			all = append(all, t)
		}
	}
	return all, nil
}

// seedReason is the reason of a version the start puts in force with no declaration; with one it is the start of the reason that names it.
const seedReason = "put in force by the start"

// declaredReason is the reason of a version a declaration of the owners puts in force: the key of the set and the request.
func declaredReason(key, request string) string {
	return fmt.Sprintf("%s by the declaration of the owners %s (request %s)", seedReason, key, request)
}

// putTables puts the tables of the entries (of the form of seeds/decisions.json, already checked) in force as new versions with the reason given.
func (j *Judge) putTables(ctx context.Context, tx model.Tx, peers map[string]model.Resource, tables []seedTable, by model.Stamp, reason string) error {
	for _, t := range tables {
		if !t.goesInForce(peers) {
			continue
		}
		if err := j.putInForce(ctx, tx, peers, t, by, reason); err != nil {
			return tableFault("the seed table of "+t.Resource, err)
		}
	}
	return nil
}

// goesInForce leaves out flows and the outbox table of an app with no handler.
func (t seedTable) goesInForce(peers map[string]model.Resource) bool {
	_, ok := peers[t.Resource]
	return t.isTable() && (ok || t.Resource != model.ResOutboxMessage)
}

// putInForce adds the table of t as the version in force of the permission table of its resource: a version, then the activation of the
// decision, which points it at that version, as the API's activation does (the decision's hook checks the table, the handlers' Needs run, the
// outbox events are the API's). The decision is made, with t's name (with a random tail when a live
// decision holds it), when the resource has none. The writes are core's own declaration's ([engine.SeedDirect]): no rule judges them.
func (j *Judge) putInForce(ctx context.Context, tx model.Tx, peers map[string]model.Resource, t seedTable, by model.Stamp, reason string) error {
	ds, err := tx.List(model.ResDecision, eqQuery("resource", t.Resource))
	if err != nil {
		return err
	}
	var d model.Record
	if len(ds) == 1 {
		d = ds[0]
	}
	v, err := saveVersion(ctx, tx, peers, t, d, by, reason)
	if err != nil {
		return err
	}
	// A hand-over replaces a core table even if an earlier version came from the application.
	if id := versionlife.Str(d, "active_version_id"); id != "" {
		old, ok, err := tx.Get(model.ResDecisionVersion, id)
		if err != nil {
			return err
		}
		if ok && old["decision_id"] == d["id"] && !versionlife.SameJSON(old["table"], v["table"]) {
			j.met.replaced = append(j.met.replaced, tableInForce(d))
		}
	}
	_, err = seedHandle(ctx, tx, peers, by).Action(model.ResDecision, versionlife.Str(v, "decision_id"), model.ActionActivate, map[string]any{"active_version_id": versionlife.Str(v, "id")})
	return err
}

// eqQuery is the first row of a resource whose field is v.
func eqQuery(field, v string) model.Query {
	return model.Query{Filters: []model.Where{{Field: field, Type: model.String, Cmp: model.Eq, Value: v}}, SortField: "created_at", SortType: model.Time, Limit: 1}
}

// saveVersion saves the table of t as a draft version of the decision d of its resource, which it makes (under t's name,
// with a random tail when a live decision holds it) when the resource has none.
func saveVersion(ctx context.Context, tx model.Tx, peers map[string]model.Resource, t seedTable, d model.Record, by model.Stamp, reason string) (model.Record, error) {
	if d == nil {
		name := t.Name
		taken, err := tx.List(model.ResDecision, eqQuery("name", name))
		if err != nil {
			return nil, err
		}
		if len(taken) > 0 {
			name = name[:min(len(name), 54)] + "-" + model.NewID()[:8]
		}
		if d, err = seedHandle(ctx, tx, peers, by).Create(model.ResDecision, map[string]any{"name": name, "resource": t.Resource}); err != nil {
			return nil, err
		}
	}
	var doc any
	if err := wirejson.Unmarshal(t.Table, &doc); err != nil {
		return nil, err
	}
	return seedHandle(ctx, tx, peers, by).Create(model.ResDecisionVersion, map[string]any{"table": doc, "reason": reason, "decision_id": versionlife.Str(d, "id")})
}

// Shipped judges the identity handler by the tables supplied with the program.
// Law: Duties.closed_judgment
func (j *Judge) Shipped(ctx context.Context) context.Context {
	return context.WithValue(ctx, activatingKey{}, shipped(resourcesOf(j.seed)))
}

// OwnerKey is the same key DeclareOwners inserts.
func OwnerKey(owners []string) string { _, key := ownersKey(owners); return key }
