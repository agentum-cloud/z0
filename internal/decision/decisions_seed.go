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
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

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

// Declare is the owner declaration of the start, all of it in tx: owners is the set as [OwnerSet] gives it, peers the
// resources as the engine serves them (their outbox handlers get an event for each write of the seed). An empty set declares nothing: on a
// store that never had a decision the app's own tables ([z0.WithSeed]) go in force, with a warning. A set is written once: a set already
// declared writes nothing (no version, no event) and last says whether it is still the newest. A new set acts, in this order: its row (on a
// hand-over, then each seed flow whose name no live flow has, made again: [Judge.patchFlows]), the
// app's own tables (all when no decision ever was, else those of core's own resources only, the ones seeds/decisions.json names: each is put
// back in force from code), core's tables for the owners (those of a resource the app's tables do not rule: the developer's table wins), each
// with the rows of the seed entries that extend it. The app's own are its tables and those of a module for the resources it declares: a foreign one
// ([seedTable]) takes nobody's place and is saved as a draft. Any error rolls the row back with the rest, so a refused set is not burnt. resolve, when not nil,
// turns each key of owners into the actor id $actor.owner compares, after the app's own tables are in force; every key must resolve to an id
// and the ids are written on the row (z0_owner.ids: the set in force, read by id). The context it is given makes the rules judge its writes by the app's own tables ([z0.WithSeed]) and never by the live ones, which
// the departing owners can edit: a resource the app seeds no table for is closed to it. makeRecord, when not nil, makes each record
// entry of the seed (a first record of a resource: {"name", "resource", "record"}), in the same transaction and the same mode of judging as
// resolve, at the first install only (no decision ever was) and after the tables and the flows; an error rolls the install back, naming the entry.
//
// Before it writes anything it reads which resources of the program are new here ([Judge.meet]). On a store that had a decision it puts the first
// tables of a module's new resources in force ([Judge.openNew]), whoever the owners are, and offers the rest of the seed as drafts; and it ends by
// keeping the name of every resource the program serves. The caller asks the Needs of [Judge.Asks] before it commits.
func (j *Judge) Declare(ctx context.Context, tx model.Tx, owners []string, peers map[string]model.Resource, resolve func(ctx context.Context, key string) (string, error),
	makeRecord func(ctx context.Context, resource string, rec map[string]any) error) (inserted, last bool, err error) {
	j.waiting = nil // a transaction that runs again finds them anew
	if j.met, err = j.meet(tx); err != nil {
		return false, false, err
	}
	if inserted, last, err = j.declare(ctx, tx, owners, peers, resolve, makeRecord); err != nil {
		return inserted, last, err
	}
	// every resource served, those with no table and the application's own too: one left out would be new to a later start, closed on purpose or not
	// Law: FirstRules.known_only_opened_opens
	return inserted, last, tx.Know(j.met.missing)
}

// declare is [Judge.Declare] between the reads and the names it keeps.
func (j *Judge) declare(ctx context.Context, tx model.Tx, owners []string, peers map[string]model.Resource, resolve func(ctx context.Context, key string) (string, error),
	makeRecord func(ctx context.Context, resource string, rec map[string]any) error) (inserted, last bool, err error) {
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
		j.putForeign(ctx, tx, peers, by)
		return false, false, j.putRecords(ctx, makeRecord)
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
		j.patchFlows(ctx, tx, peers, by)
	}
	if err := j.putTables(ctx, tx, peers, own, by, reason); err != nil {
		return false, false, err
	}
	if resolve != nil { // else the set in force is the keys as given
		rctx := context.WithValue(ctx, activatingKey{}, shipped(resourcesOf(j.seed))) // the resolve is judged by the app's own tables, never the live ones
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
		j.putForeign(ctx, tx, peers, by)
		if err := j.putRecords(ctx, makeRecord); err != nil {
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

// handed are the entries whose tables the declaration of a set of owners that is new puts in force, in this order: the app's own, all of them when
// no decision ever was, and at a hand-over only those of core's resources, put back in force from the code (an edit of them through the API ends
// with the set that made it), the others left as they are; then core's for the owners, each with the rows that extend it, but those of a
// resource the app's tables rule. A foreign table rules none, core's stand beside it, and [seedTable.goesInForce] leaves it out.
// Law: FirstRules.own_only
func (j *Judge) handed() (own, core []seedTable, err error) {
	tables, err := parseSeed(seedTables)
	if err != nil {
		return nil, nil, err
	}
	seeded := resourcesOf(j.seed)
	without := func(ts []seedTable, rules func(string) bool) []seedTable {
		return slices.DeleteFunc(slices.Clone(ts), func(t seedTable) bool { return rules(t.Resource) })
	}
	own = without(j.seed, func(r string) bool { return !j.met.install && !ofCore(r) })
	merged, _ := extended(tables, j.seed)
	return own, without(merged, func(r string) bool { _, ok := seeded[r]; return ok }), nil
}

// putRecords makes each record entry of the seed through makeRecord, in the order given, judged by the app's own tables ([z0.WithSeed]) and never
// by the live ones, as the owner resolve is: a resource the app seeds no table for is closed to it. The first refusal ends the install and
// names the entry. It runs at the first install only.
func (j *Judge) putRecords(ctx context.Context, makeRecord func(context.Context, string, map[string]any) error) error {
	rctx := context.WithValue(ctx, activatingKey{}, shipped(resourcesOf(j.seed)))
	for _, t := range j.seed {
		if t.Record == nil {
			continue
		}
		var rec map[string]any
		if err := wirejson.Unmarshal(t.Record, &rec); err != nil {
			return fmt.Errorf("policy: the seed record %s of %s: %w", t.Name, t.Resource, err)
		}
		if makeRecord == nil {
			return fmt.Errorf("policy: the seed record %s of %s: no plugin makes records here", t.Name, t.Resource)
		}
		if err := makeRecord(rctx, t.Resource, rec); err != nil {
			return fmt.Errorf("policy: the seed record %s of %s: %w", t.Name, t.Resource, err)
		}
	}
	return nil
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

// resourcesOf is the tables a start may put in force, by the resource they rule (a later entry of a resource wins): never a foreign one, so nothing is
// judged by one before an owner activates it, and no flow goes in force for it.
func resourcesOf(tables []seedTable) map[string]seedTable {
	out := map[string]seedTable{}
	for _, t := range tables {
		if t.isTable() && !t.foreign { // a flow rules no resource, nor does a record, nor an extend of core's table alone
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

// seedTable is one entry of a seed document: a table (resource and table), a flow (definition) or a record (resource and record), named. A
// table marked Extend holds inputs and rows alone, appended to the table another entry, or core, seeds for its resource; from is each
// extend merged into the table, as the reason of its version names it ([sources]); module is the plugin whose document has it, "" the application's.
// foreign says the entry is a module's for a resource which that module does not declare (the application's, another module's or core's): a table is
// then a draft at every start, and rows go in force with the table they extend; guests are the foreign rows merged into the table.
type seedTable struct {
	Name       string          `json:"name"`
	Title      string          `json:"title"` // of a flow: what a person calls it
	Resource   string          `json:"resource"`
	Table      json.RawMessage `json:"table"`
	Definition json.RawMessage `json:"definition"`
	Record     json.RawMessage `json:"record"`
	Extend     bool            `json:"extend"`
	from       []string
	module     string
	foreign    bool
	guests     []seedTable
}

// isTable says t is a first table of its resource: no flow, no record, and no rows for another entry's table.
func (t seedTable) isTable() bool { return t.Definition == nil && t.Record == nil && !t.Extend }

// tableLists are the inputs and the rows of a table: all an extend's table may hold, and what the merge appends to.
type tableLists struct {
	Inputs []json.RawMessage `json:"inputs"`
	Rows   []json.RawMessage `json:"rows"`
}

// extended is tables with the inputs and rows of each extend entry of ext appended, in order, to the table entry of its resource, and that
// entry's from naming them; the extends of a resource no entry of tables seeds are rest, as they are. Allow rows added only widen and deny rows
// only narrow, so the merged table needs no law of its own. [CheckSeeds] has refused what would not merge (a key or a name given twice, a
// table that holds no lists), so no error is left here.
// Law: Tables.allow_monotone
func extended(tables, ext []seedTable) (out, rest []seedTable) {
	out = slices.Clone(tables)
	for _, x := range ext {
		if !x.Extend {
			continue
		}
		i := slices.IndexFunc(out, func(t seedTable) bool {
			return t.Resource == x.Resource && t.isTable()
		})
		if i < 0 {
			rest = append(rest, x)
			continue
		}
		out[i].Table, _ = extendTable(out[i].Table, x.Table)
		out[i].from = append(slices.Clip(out[i].from), entryOf(x))
		if x.foreign {
			out[i].guests = append(slices.Clip(out[i].guests), x)
		}
	}
	return out, rest
}

// extendTable is the table base with the inputs and the rows of ext appended, read as the table reader reads them (a member given twice
// refused, the names exact) and ext holding inputs and rows alone. It only appends: [CheckSeeds] has refused a name or a key of ext that base
// gives.
func extendTable(base, ext json.RawMessage) (json.RawMessage, error) {
	var t map[string]json.RawMessage
	var add tableLists
	if err := wirejson.Unmarshal(base, &t); err != nil {
		return nil, err
	}
	if err := wirejson.UnmarshalStrict(ext, &add); err != nil {
		return nil, err
	}
	if t == nil {
		t = map[string]json.RawMessage{}
	}
	for member, list := range map[string][]json.RawMessage{"inputs": add.Inputs, "rows": add.Rows} {
		if len(list) == 0 {
			continue
		}
		var have []json.RawMessage
		if raw, ok := t[member]; ok {
			if err := wirejson.Unmarshal(raw, &have); err != nil {
				return nil, err
			}
		}
		t[member], _ = json.Marshal(append(have, list...))
	}
	return json.Marshal(t)
}

// nameOf is the text of the member id of the object e ("" when it has none).
func nameOf(e json.RawMessage, id string) string {
	var o map[string]json.RawMessage
	var s string
	_ = wirejson.Unmarshal(e, &o)
	_ = wirejson.Unmarshal(o[id], &s)
	return s
}

// entryOf is what the reason of a version of a merged table says of the extend x: its entry, and the count of its rows and inputs. A row's
// key leads to its entry in the code; the keys themselves would pass the reason's bound.
func entryOf(x seedTable) string {
	var t tableLists
	_ = wirejson.Unmarshal(x.Table, &t)
	s := fmt.Sprintf("%q (%s", x.Name, howMany(len(t.Rows), "row"))
	if len(t.Inputs) > 0 {
		s += ", " + howMany(len(t.Inputs), "input")
	}
	return s + ")"
}

func howMany(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// addedBy starts what the reason of a version of a merged table says of its extends; a later start reads it in the reason of the version
// in force ([extendedInForce]).
const addedBy = "; rows added by the seed "

// sources is what the reason of a version of a merged table adds to it: each entry that extends it ([entryOf]); "" when none does.
func sources(from []string) string {
	switch len(from) {
	case 0:
		return ""
	case 1:
		return addedBy + "entry " + from[0]
	}
	return addedBy + "entries " + strings.Join(from, ", ")
}

// tableKeys are the row keys and the input names of a seed table (`row "k"`, `input "n"`), each mapped to src, the entry it comes from, read as
// the table reader reads them (a member given twice refused, the names exact). An extend's table (only) holds inputs and rows alone: the
// base's hit, outputs and default rule the merged table.
func tableKeys(table json.RawMessage, src string, only bool) (map[string]string, error) {
	var t tableLists
	read := wirejson.Unmarshal
	if only {
		read = wirejson.UnmarshalStrict
	}
	if err := read(table, &t); err != nil {
		return nil, fmt.Errorf("WithSeed: the table of %s is no table to extend or to extend with (an extend's holds inputs and rows alone): %w", src, err)
	}
	out := map[string]string{}
	for _, in := range t.Inputs {
		out[fmt.Sprintf("input %q", nameOf(in, "name"))] = src
	}
	for _, r := range t.Rows {
		out[fmt.Sprintf("row %q", nameOf(r, "key"))] = src
	}
	return out, nil
}

// mintFlows makes each flow of the app's seed documents, with its name and its title alone, before any table: a table of the same start may name it, and
// the id made here is the flow's for good (a later seed finds it by name, never makes a second). It runs at the first install only.
func (j *Judge) mintFlows(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) (map[string]string, error) {
	ids := map[string]string{}
	for _, t := range j.seed {
		if t.Definition == nil {
			continue
		}
		f, err := seedHandle(ctx, tx, peers, by).Create(model.ResFlow, flowOf(t))
		if err != nil {
			return nil, fmt.Errorf("policy: the seed flow %s: %w", t.Name, err)
		}
		ids[t.Name] = versionlife.Str(f, "id")
	}
	return ids, nil
}

// putFlows saves the definition of each flow of the seed documents as a draft version of the flow minted for it (ids), then puts it in force
// when every resource it calls has a table in have, the tables this start puts in force; else it stays a draft, for the owner to activate. Its check is
// the flow Hook's, after the tables, so the names it holds exist.
func (j *Judge) putFlows(ctx context.Context, tx model.Tx, peers map[string]model.Resource, ids map[string]string, have map[string]seedTable, by model.Stamp) error {
	for _, t := range j.seed {
		if t.Definition == nil {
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
		ready := err == nil
		for _, r := range called {
			_, ok := have[r]
			ready = ready && ok
		}
		if !ready { // a draft: what it calls has no table of this start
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

// patchSeed is the seed of a later start: each entry of the app's and the modules' documents (never core's own tables, which a
// hand-over puts back, but those an entry extends, [Judge.laterSeed]) whose stored form no version of its flow or decision holds is saved as a
// draft. The version in force is never touched,
// and a version the owner deleted is gone: it is saved again only when the seed changes. A flow is found by its name, and made
// again, with a draft, when none has it (the owner renamed it). The flows go first: a table may name one. An entry whose check or save is
// refused (a table it names that the owners renamed or deleted) is logged and skipped: the owners' data never stops a later start. The one
// error it has is of a first table ([Judge.openNew]), which goes in force between the two.
func (j *Judge) patchSeed(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) error {
	j.patchFlows(ctx, tx, peers, by)
	if err := j.openNew(ctx, tx, peers, by); err != nil {
		return err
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
func (j *Judge) patchFlows(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) {
	for _, t := range j.seed { // laterSeed changes tables alone: its flows are these
		if t.Definition == nil {
			continue
		}
		if err := j.patchFlow(ctx, tx, peers, by, t); err != nil { // the owners' data never stops a later start: the entry is skipped and said
			slog.Warn("policy: a later seed entry is not offered", "entry", t.Name, "error", err)
		}
	}
}

// patchTables is the second pass of patchSeed, after the flows: the tables of the later seed, and the log line of each record.
func (j *Judge) patchTables(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) {
	seed, err := j.laterSeed(tx)
	if err != nil { // the extends of core's tables are not offered; the rest is
		slog.Warn("policy: the later seed of core's tables an entry extends is not offered", "error", err) //mutant:equivalent drop-call a log line: the start goes on and offers the rest either way
	}
	for _, t := range seed {
		var err error
		switch {
		case t.Record != nil: // a record is first data: a later seed never makes it again, and each start says so
			slog.Info("policy: a seed record is first-install data and is made at the first install only; a record added by a later release, or lost since, is made through the API", "record", t.Name, "resource", t.Resource)
		case t.isTable():
			err = j.patchTable(ctx, tx, peers, by, t)
		}
		if err != nil { // the owners' data (a table they renamed or deleted) never stops a later start: the entry is skipped and said
			slog.Warn("policy: a later seed entry is not offered", "entry", t.Name, "error", err)
		}
	}
}

func (j *Judge) patchFlow(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp, t seedTable) error {
	var def any
	if err := wirejson.Unmarshal(t.Definition, &def); err != nil {
		return err
	}
	rows, err := tx.List(model.ResFlow, eqQuery("name", t.Name))
	if err != nil {
		return err
	}
	var f model.Record
	if len(rows) == 1 {
		f = rows[0]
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

// Say logs what the last [Judge.Declare] did: the owners it declared, a line for each first table it put in force, one line, once, of an
// installation it opened nothing on ([meeting.older]); then a line for each table of a module the application's own takes the place of, for
// that leaves out the module's deny rows too; and what it found of the seed that is not in force, one line for each entry, at every start, until an owner puts
// a later version in force. The caller asks for it when the transaction has committed: one that runs again would name what is not there.
func (j *Judge) Say() {
	j.met.say()
	for _, t := range j.left {
		slog.Info("policy: the application's table of a resource takes the place of the module's, and no row of the module's holds; an entry marked \"extend\": true adds rows to it instead",
			"resource", t.Resource, "module", t.module, "entry", t.Name)
	}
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
		if isTable && w.t.foreign {
			const given = "a plugin gives this table for a resource that it does not declare, which no start puts in force. "
			now, cure = given+"The version in force still holds", "Nothing is to be done to keep that one; if this table is to take its place, an owner activates the version"
			if w.active == "" {
				now, cure = given+"The resource is closed until an owner activates a version", "An owner activates this one"
			}
			if ofCore(w.t.Resource) {
				cure = "A resource of core has core's own table, which goes in force with the owners: a plugin adds rows to that by an entry marked \"extend\": true"
			}
			says = append(says, "plugin", w.t.module, "entry", w.t.Name)
		}
		if w.active == "" && isTable && (!w.t.foreign || !ofCore(w.t.Resource)) { // this start did not open it: somebody closed the resource, or it is no module's own table
			cure += ", if the resource is to be open"
		}
		if len(w.tableless) > 0 {
			cure = "The flow calls what has no table in force (" + strings.Join(w.tableless, ", ") + "): put a table of each in force, then an owner activates the version"
		}
		if w.ownerless {
			cure += ". No owner is declared yet: <app> init --owner OWNER"
		}
		slog.Warn("policy: the seed of this program is saved and is NOT in force: "+now+". "+cure, says...)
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

// laterSeed is the seed of a later start: j.seed with each extend of core's table replaced by that table of core's with the rows of the extends
// there are now. Core's table of a resource the app does not seed is
// offered, as an app's own table is, when an extend names it now or its version in force was extended: a release that drops every extend of
// a table offers it without them, on core's table as on a plugin's. A hand-over puts core's tables back in force; a later start offers no
// other of them. With no owner ever declared core's tables were never in force: the extends stay, and patchSeed skips them.
func (j *Judge) laterSeed(tx model.Tx) ([]seedTable, error) {
	ids, err := tx.OwnerIDs()
	if err != nil || ids == "" {
		return j.seed, err
	}
	core, err := parseSeed(seedTables)
	if err != nil {
		return j.seed, err
	}
	merged, _ := extended(core, j.seed) // CheckSeeds has refused an extend of a resource core does not seed
	app := resourcesOf(j.seed)
	out := slices.DeleteFunc(slices.Clone(j.seed), func(t seedTable) bool { return t.Extend })
	for _, t := range merged {
		if _, own := app[t.Resource]; own { // the app's own table rules it, with its extends
			continue
		}
		offer := len(t.from) > 0
		if !offer {
			if offer, err = extendedInForce(tx, t.Resource); err != nil {
				return j.seed, err
			}
		}
		if offer {
			out = append(out, t)
		}
	}
	return out, nil
}

// extendedInForce says the reason of the version in force of resource's table names an extend's entry ([sources]).
func extendedInForce(tx model.Tx, resource string) (bool, error) {
	ds, err := tx.List(model.ResDecision, eqQuery("resource", resource))
	if err != nil || len(ds) == 0 {
		return false, err
	}
	id := versionlife.Str(ds[0], "active_version_id")
	if id == "" {
		return false, nil
	}
	v, ok, err := tx.Get(model.ResDecisionVersion, id)
	return ok && strings.Contains(versionlife.Str(v, "reason"), addedBy), err
}

// putForeign saves each foreign table of the first install as a draft, after the tables in force, core's among them, so that it is the version that
// waits. One whose save is refused is logged and left out, as at every later start ([Judge.patchTables]): it is not the application's own.
// Law: FirstRules.first_install
func (j *Judge) putForeign(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) {
	for _, t := range j.seed {
		if !t.isTable() || !t.foreign {
			continue
		}
		if err := j.patchTable(ctx, tx, peers, by, t); err != nil {
			slog.Warn("policy: a table that a plugin gives for a resource it does not declare is not offered", "plugin", t.module, "entry", t.Name, "error", err)
		}
	}
}

func (j *Judge) patchTable(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp, t seedTable) error {
	reason := "offered by the start: the seed changed"
	if t.foreign {
		reason = fmt.Sprintf("offered by the start: the plugin %q gives it, and does not declare the resource", t.module)
	}
	ds, err := tx.List(model.ResDecision, eqQuery("resource", t.Resource))
	if err != nil {
		return err
	}
	var d model.Record // the decision of the resource, nil when it has none
	if len(ds) == 1 {
		d = ds[0]
		var doc any
		if err := wirejson.Unmarshal(t.Table, &doc); err != nil {
			return err
		}
		stored, fs, _ := resolveFlowRefs(doc, func(n string) (string, bool) { return j.flowID(seedCtx(ctx, tx, peers, by), n, true) })
		if fs.err() == nil { // a fault is the save's to tell
			if had, waits, err := heldVersion(tx, model.ResDecisionVersion, "decision_id", d, "table", stored); had != "" || err != nil {
				if waits {
					return j.wait(tx, t, d, had, nil)
				}
				return err
			}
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

// seedOf is the entries of the documents of [z0.WithSeed], in the order given, each extend merged into the entry it extends ([extended]); an
// extend of core's table is kept last, marked, for the declaration to merge into core's, which a foreign table does not take the place of. An
// extend of a foreign table of any other resource is in the draft with it. declares is [Options.Declares]. A module's table of a resource the application seeds is
// left out: the application's takes its place, and no version of the module's is saved. [CheckSeeds] refuses a document that does not parse
// before the judge is made, so none is left out for that here.
// Law: FirstRules.app_table_meant
func seedOf(docs []SeedDoc, declares map[string]string) []seedTable {
	all, _ := entriesOf(docs, declares)
	var tables, besideCore []seedTable
	for _, t := range all {
		switch {
		case t.Extend:
		case t.foreign && t.isTable() && ofCore(t.Resource):
			besideCore = append(besideCore, t)
		default:
			tables = append(tables, t)
		}
	}
	out, rest := extended(tables, all)
	return slices.Concat(out, besideCore, rest)
}

// entriesOf is every entry of the documents, in the order given, but the tables of modules the application's own take the place of: they are left.
func entriesOf(docs []SeedDoc, declares map[string]string) (all, left []seedTable) {
	theApps := appTables(docs)
	for _, doc := range docs {
		tables, _ := parseSeed(doc.JSON)
		for _, t := range tables {
			t.module, t.foreign = doc.Module, doc.Module != "" && declares[t.Resource] != doc.Module
			if t.replaced(theApps) {
				left = append(left, t)
			} else {
				all = append(all, t)
			}
		}
	}
	return all, left
}

// SeedDoc is one seed document: the JSON of [z0.WithSeed], and the module that gives it (z0.Plugin.Seed), "" for the application.
type SeedDoc struct {
	Module string
	JSON   []byte
}

// appTables are the resources the application itself seeds a table of.
func appTables(docs []SeedDoc) map[string]bool {
	out := map[string]bool{}
	for _, doc := range docs {
		tables, _ := parseSeed(doc.JSON) // CheckSeeds says what does not parse
		for _, t := range tables {
			if doc.Module == "" && t.isTable() {
				out[t.Resource] = true
			}
		}
	}
	return out
}

// replaced says t is a module's table of a resource the application seeds one of (theApps: [appTables]).
func (t seedTable) replaced(theApps map[string]bool) bool {
	return t.module != "" && t.isTable() && theApps[t.Resource]
}

// SeedRecord is one record entry of the documents of [z0.WithSeed]: its name, the resource it is a first record of, and the members it names, sorted.
type SeedRecord struct {
	Name, Resource string
	Members        []string
}

// Records are the record entries of the documents, in the order given (a document that does not parse names none: [CheckSeeds] says it).
func Records(docs []SeedDoc) []SeedRecord {
	var out []SeedRecord
	for _, t := range seedOf(docs, nil) {
		if t.Record != nil {
			var members map[string]json.RawMessage
			_ = json.Unmarshal(t.Record, &members) // CheckSeeds has checked it is an object
			out = append(out, SeedRecord{t.Name, t.Resource, slices.Sorted(maps.Keys(members))})
		}
	}
	return out
}

// CheckSeeds refuses the documents of [z0.WithSeed], in the order given, when one does not parse, an entry has not the shape of its kind (a flow
// has a name and a definition; a table a name, a resource and a table; a record a name, a resource and a record), or one resource, or one name, is
// seeded twice (a record's name is its own key, and a resource may have many records): the error names both entries. A table of the application
// is no second one beside a module's: it takes its place ([seedOf]). A table marked extend
// is no second table of its resource: it must extend one, another entry's or core's own, and it holds inputs and rows alone, none of a name
// or key that table, or an extend of it before, gives (each source is named), and that is core's table where only a module gives another; the extends of one table are no more than the reason of its
// version can name. A document is read as the table reader reads one: a member given twice is refused, and the names are exact. It is the
// one check of the seeds: the judge takes what it lets through as it is.
func CheckSeeds(docs []SeedDoc) error {
	type entry struct {
		name, at, module string
		table            json.RawMessage
	}
	type extension struct {
		t  seedTable
		at string
	}
	byResource, byName, byFlow, byRecord := map[string]entry{}, map[string]entry{}, map[string]entry{}, map[string]entry{}
	var extends []extension
	theApps := appTables(docs)
	for i, doc := range docs {
		tables, err := parseSeed(doc.JSON)
		if err != nil {
			return fmt.Errorf("WithSeed %d: %w", i+1, err)
		}
		for k, t := range tables {
			e := entry{name: t.Name, at: fmt.Sprintf("WithSeed %d, entry %d", i+1, k+1)}
			if t.Title != "" && t.Definition == nil {
				return fmt.Errorf("WithSeed: %s: only a flow has a title here, not name %q", e.at, t.Name)
			}
			if t.Extend && (t.Record != nil || t.Definition != nil) {
				return fmt.Errorf("WithSeed: %s: only a table extends another, not a flow or a record", e.at)
			}
			if t.Record != nil { // a record has a name, a resource and a record (a JSON object), and no table and no definition; its name is its own key
				if t.Name == "" || t.Resource == "" || t.Table != nil || t.Definition != nil || !bytes.HasPrefix(bytes.TrimSpace(t.Record), []byte("{")) {
					return fmt.Errorf("WithSeed: %s: a record has a name, a resource and a record (an object) and no table or definition, not name %q resource %q", e.at, t.Name, t.Resource)
				}
				if first, ok := byRecord[t.Name]; ok {
					return fmt.Errorf("WithSeed: the record %q is given twice, by %s and by %s", t.Name, first.at, e.at)
				}
				byRecord[t.Name] = e
				continue
			}
			if t.Definition != nil { // a flow name is its own key: a table may carry the same name
				if t.Name == "" || t.Resource != "" || t.Table != nil {
					return fmt.Errorf("WithSeed: %s: a flow has a name and a definition, not name %q resource %q", e.at, t.Name, t.Resource)
				}
				if first, ok := byFlow[t.Name]; ok {
					return fmt.Errorf("WithSeed: the flow %q is given twice, by %s and by %s", t.Name, first.at, e.at)
				}
				byFlow[t.Name] = e
				continue
			}
			if t.Name == "" || t.Resource == "" {
				return fmt.Errorf("WithSeed: %s: each table has a name and a resource of its own, not name %q resource %q", e.at, t.Name, t.Resource)
			}
			if t.module = doc.Module; t.replaced(theApps) {
				continue
			}
			if t.Extend {
				extends = append(extends, extension{t, e.at})
			} else {
				if first, ok := byResource[t.Resource]; ok {
					return fmt.Errorf("WithSeed: the resource %q is seeded twice, by %q (%s) and by %q (%s): a resource has one first table (an entry marked \"extend\" adds rows to it, and a whole table of the application's own, in z0.WithSeed, takes the place of every plugin's)", t.Resource, first.name, first.at, e.name, e.at)
				}
				byResource[t.Resource] = entry{t.Name, e.at, t.module, t.Table}
			}
			if first, ok := byName[t.Name]; ok {
				return fmt.Errorf("WithSeed: the name %q is given twice, by the entry of resource %q (%s) and by that of %q (%s)", t.Name, first.name, first.at, t.Resource, e.at)
			}
			byName[t.Name] = entry{name: t.Resource, at: e.at}
		}
	}
	core, _ := parseSeed(seedTables) // core's own document parses: every declaration of the owners parses it too
	coreOf := resourcesOf(core)
	keys := map[string]map[string]string{} // by resource: each row key and input name of its merged table so far, and where it comes from
	from := map[string][]string{}          // by resource: its extends, as the reason of its version names them
	for _, x := range extends {
		have := keys[x.t.Resource]
		if have == nil {
			base, ok := byResource[x.t.Resource]
			src := fmt.Sprintf("the entry %q (%s)", base.name, base.at)
			if c, isCore := coreOf[x.t.Resource]; !ok || isCore && base.module != "" {
				if !isCore {
					return fmt.Errorf("WithSeed: %s extends the table of %q, which no entry and not core seeds", x.at, x.t.Resource)
				}
				base.table, src = c.Table, "core's table"
			}
			var err error
			if have, err = tableKeys(base.table, src, false); err != nil {
				return err
			}
			keys[x.t.Resource] = have
		}
		add, err := tableKeys(x.t.Table, fmt.Sprintf("the entry %q (%s)", x.t.Name, x.at), true)
		if err != nil {
			return err
		}
		for _, k := range slices.Sorted(maps.Keys(add)) {
			if first, ok := have[k]; ok {
				return fmt.Errorf("WithSeed: the %s of the table of %q is given by %s and by %s", k, x.t.Resource, first, add[k])
			}
			have[k] = add[k]
		}
		from[x.t.Resource] = append(from[x.t.Resource], entryOf(x.t))
	}
	// the reason of a merged table's version names every extend, never cut: the longest is a declaration's (its key, 64 hex, and its request)
	longest := declaredReason(strings.Repeat("0", 64), model.NewID())
	for _, r := range slices.Sorted(maps.Keys(from)) {
		if n := utf8.RuneCountInString(longest + sources(from[r])); n > maxReason {
			return fmt.Errorf("WithSeed: the entries that extend the table of %q, %s, are more than the reason of its version can name (%d characters, at most %d): give fewer, or shorter names",
				r, strings.Join(from[r], ", "), n, maxReason)
		}
	}
	return nil
}

// seedReason is the reason of a version the start puts in force with no declaration; with one it is the start of the reason that names it.
const seedReason = "put in force by the start"

// maxReason is the bound of a version's reason, in characters (its MaxLen in the root).
const maxReason = 500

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
			err = tableFault("the seed table of "+t.Resource, err)
			refused, is := errors.AsType[*SeedRefusal](err)
			if cure := j.Cure(t.Resource); is && cure != "" { // t is core's own table, beside a plugin's: its activation asks the Needs, before [Judge.Unmet] could say it
				return &SeedRefusal{fmt.Errorf("%w; %s", refused.error, cure)}
			}
			return err
		}
	}
	return nil
}

// goesInForce says t is a table of a resource of the app, peers, that a start may put in force: not a foreign one; not a flow, put in force by putFlows, with no resource and no table of its own; nor a
// record, made by putRecords; nor an extend of core's table, which goes in with core's; nor core's table of a resource only an app with a handler has.
func (t seedTable) goesInForce(peers map[string]model.Resource) bool {
	_, ok := peers[t.Resource]
	return t.isTable() && !t.foreign && (ok || t.Resource != model.ResOutboxMessage)
}

// putInForce adds the table of t as the version in force of the permission table of its resource: a version, then the activation of the
// decision, which points it at that version, as the API's activation does (the decision's hook checks the table, the handlers' Needs run, the
// outbox events are the API's). The decision is made, with t's name (with a random tail when a live
// decision holds it), when the resource has none. The writes are core's own declaration's ([engine.SeedDirect]): no rule judges them.
func (j *Judge) putInForce(ctx context.Context, tx model.Tx, peers map[string]model.Resource, t seedTable, by model.Stamp, reason string) error {
	v, err := saveVersion(ctx, tx, peers, t, nil, by, reason)
	if err != nil {
		return err
	}
	_, err = seedHandle(ctx, tx, peers, by).Action(model.ResDecision, versionlife.Str(v, "decision_id"), model.ActionActivate, map[string]any{"active_version_id": versionlife.Str(v, "id")})
	j.met.added = append(j.met.added, t.guests...)
	return err
}

// eqQuery is the first row of a resource whose field is v.
func eqQuery(field, v string) model.Query {
	return model.Query{Filters: []model.Where{{Field: field, Type: model.String, Cmp: model.Eq, Value: v}}, SortField: "created_at", SortType: model.Time, Limit: 1}
}

// saveVersion saves the table of t as a draft version of the decision d of its resource (nil: it reads it), which it makes (under t's name,
// with a random tail when a live decision holds it) when the resource has none.
func saveVersion(ctx context.Context, tx model.Tx, peers map[string]model.Resource, t seedTable, d model.Record, by model.Stamp, reason string) (model.Record, error) {
	if d == nil {
		ds, err := tx.List(model.ResDecision, eqQuery("resource", t.Resource))
		if err != nil {
			return nil, err
		}
		if len(ds) == 1 {
			d = ds[0]
		}
	}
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
	return seedHandle(ctx, tx, peers, by).Create(model.ResDecisionVersion, map[string]any{"table": doc, "reason": reason + sources(t.from), "decision_id": versionlife.Str(d, "id")})
}
