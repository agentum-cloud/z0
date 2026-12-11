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

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
	"github.com/agentum-cloud/z0/internal/wirejson"
)

// seedTables are the first permission tables of core's seven resources (the decision tables and the flows); "@owners" stands for the owners' ids.
//
//go:embed seeds/decisions.json
var seedTables []byte

// Start compiles every permission table in force, so that one the deploy made invalid is said at start and not at its first request. It
// returns the resources no table in force rules, sorted. It runs after [Judge.Declare].
func (j *Judge) Start(tx model.Tx) ([]string, error) {
	return j.untabled(engine.NewHandle(context.Background(), tx, j.cat.Resources, model.Stamp{}).Reader())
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

// Declare is the owner declaration of the start, all of it in tx (the law L3, D1 to D9): owners is the set as [OwnerSet] gives it, peers the
// resources as the engine serves them (their outbox handlers get an event for each write of the seed). An empty set declares nothing: on a
// store that never had a decision the app's own tables ([z0.WithSeed]) go in force, with a warning. A set is written once: a set already
// declared writes nothing (no version, no event) and last says whether it is still the newest. A new set acts, in this order: its row, the
// app's own tables (all when no decision ever was, else those of core's seven resources only: each of the seven is put back in force from
// code), core's tables for the owners (those of a resource the app's tables do not rule: the developer's table wins), and the discard of
// every draft version (D4), so no approval of a draft counts after the table that judged its confirmers is replaced. An approval of a
// retired version, made at its current version, still counts if that version is activated again (docs/deferred.md). Any error rolls the row back with the rest, so a refused set is not burnt. resolve, when not nil,
// turns each key of owners into the actor id core's tables name, after the app's own tables are in force; every key must resolve to an id
// (D5). The context it is given makes the rules judge its writes by the app's own tables ([z0.WithSeed]) and never by the live ones, which
// the departing owners can edit: a resource the app seeds no table for is closed to it (18.2e).
func (j *Judge) Declare(ctx context.Context, tx model.Tx, owners []string, peers map[string]model.Resource, resolve func(ctx context.Context, key string) (string, error)) (inserted, last bool, err error) {
	ever, err := tx.List(ResDecision, model.Query{IncludeDeleted: true, SortField: "created_at", SortType: model.Time, Limit: 1})
	if err != nil {
		return false, false, err
	}
	by := model.Stamp{At: model.AtFrom(ctx)}
	var ids map[string]string // the flows the seed mints at the first install, by name
	if len(owners) == 0 {
		if len(ever) > 0 {
			return false, false, j.patchSeed(ctx, tx, peers, by)
		}
		slog.Warn("policy: no owner (Z0_OWNER, <app> init --owner): nobody may change the decision tables, and a resource with none is closed")
		if ids, err = j.mintFlows(ctx, tx, peers, by); err != nil {
			return false, false, err
		}
		if err = j.putSeed(ctx, tx, peers, nil, by, seedReason); err != nil {
			return false, false, err
		}
		return false, false, j.putFlows(ctx, tx, peers, ids, resourcesOf(j.seed...), by)
	}
	list, err := json.Marshal(owners)
	if err != nil {
		return false, false, err
	}
	sum := sha256.Sum256(list)
	row := model.OwnerRow{ID: model.NewID(), Owners: string(list), OwnersKey: hex.EncodeToString(sum[:]), RequestID: model.RequestIDFrom(ctx)}
	if inserted, last, err = tx.DeclareOwners(row); err != nil || !inserted {
		if err == nil && len(ever) > 0 {
			err = j.patchSeed(ctx, tx, peers, by)
		}
		return false, last, err
	}
	reason := fmt.Sprintf("%s by the declaration of the owners %s (request %s)", seedReason, row.OwnersKey, row.RequestID)
	// The app's own tables: all of them when no decision ever was; on a hand-over only those of core's resources, put back in force from the
	// code (an edit of them through the API ends with the set that made it), the others left as they are (D9).
	seeded, core := resourcesOf(j.seed...), resourcesOf(seedTables)
	if len(ever) == 0 { // the flows of the seed are made before the tables, which may name them
		if ids, err = j.mintFlows(ctx, tx, peers, by); err != nil {
			return false, false, err
		}
	}
	if err := j.putSeed(ctx, tx, peers, func(r string) bool { _, ok := core[r]; return len(ever) == 0 || ok }, by, reason); err != nil {
		return false, false, err
	}
	named := list // the actor ids the tables name: the keys as given, else their resolve
	if resolve != nil {
		rctx := context.WithValue(ctx, activatingKey{}, shipped(seeded)) // the resolve is judged by the app's own tables, never the live ones (18.2e)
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
		if named, err = json.Marshal(OwnerSet(ids)); err != nil {
			return false, false, err
		}
	}
	if err := j.putTables(ctx, tx, peers, bytes.ReplaceAll(seedTables, []byte(`["@owners"]`), named), func(r string) bool { _, ok := seeded[r]; return !ok }, by, reason); err != nil {
		return false, false, err
	}
	if len(ever) == 0 {
		maps.Copy(core, seeded) // every table of this start: core's for the owners, the app's own
		if err := j.putFlows(ctx, tx, peers, ids, core, by); err != nil {
			return false, false, err
		}
	}
	if err := discardDrafts(ctx, tx, peers, by); err != nil {
		return false, false, err
	}
	if len(ever) > 0 { // after the discard: a seed draft the hand-over discarded is a version still, and counts as the owners' discard (not offered again until the seed changes)
		if err := j.patchSeed(ctx, tx, peers, by); err != nil {
			return false, false, err
		}
	}
	slog.Info("policy: the owners are declared; the decision tables are managed by: " + strings.Join(owners, ", "))
	return true, true, nil
}

// putSeed puts the app's own tables ([z0.WithSeed]) in force, those of the resources keep says (all, when nil).
func (j *Judge) putSeed(ctx context.Context, tx model.Tx, peers map[string]model.Resource, keep func(string) bool, by model.Stamp, reason string) error {
	for _, doc := range j.seed {
		if err := j.putTables(ctx, tx, peers, doc, keep, by, reason); err != nil {
			return err
		}
	}
	return nil
}

// resourcesOf is the seed tables by the resource they rule: those of the app's own tables ([z0.WithSeed]) win over core's default for the same
// resource. A document that does not parse names none; the start says so.
func resourcesOf(docs ...[]byte) map[string]seedTable {
	out := map[string]seedTable{}
	for _, doc := range docs {
		tables, _ := parseSeed(doc)
		for _, t := range tables {
			if t.Definition == nil { // a flow rules no resource
				out[t.Resource] = t
			}
		}
	}
	return out
}

// discardDrafts discards every draft version, as the API's discard does (status discarded, the event of the move): a draft written under
// the owners before a declaration, and the approvals of it, never activate after it (D4). A version kept row stays, so its id is never reused.
// Flow versions have no approval. The loop ends because a discarded version leaves the list of drafts.
func discardDrafts(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) error {
	drafts := model.Query{Filters: []model.Where{{Field: "status", Type: model.String, Cmp: model.Eq, Value: versionlife.StatusDraft}}, SortField: "created_at", SortType: model.Time, Limit: 500}
	for {
		live, err := tx.List(ResVersion, drafts)
		if err != nil || len(live) == 0 {
			return err
		}
		for _, v := range live {
			if _, err := seedHandle(ctx, tx, peers, by).Move(ResVersion, versionlife.Str(v, "id"), "discard", nil); err != nil {
				return err
			}
		}
	}
}

// seedHandle is a fresh [engine.SeedDirect] Handle for one write of the declaration (a Handle writes a record once). Its outer request is the
// declaration's own: a create of a decision, so no version's step ([versionlife.Spec]) is made by it.
func seedHandle(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) *engine.Handle {
	return engine.SeedDirect(ctx, tx, peers, by, model.Request{Resource: ResDecision, Op: model.OpCreate})
}

// seedTable is one entry of a seed document: a table (resource and table) or a flow (definition), named.
type seedTable struct {
	Name       string          `json:"name"`
	Resource   string          `json:"resource"`
	Table      json.RawMessage `json:"table"`
	Definition json.RawMessage `json:"definition"`
}

// resFlowVersion is the resource of the versions of a flow, as resFlow is of the flows.
const resFlowVersion = "flow_version"

// mintFlows makes each flow of the app's seed documents, with its name alone, before any table: a table of the same start may name it, and
// the id made here is the flow's for good (a later seed finds it by name, never makes a second). It runs at the first install only.
func (j *Judge) mintFlows(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) (map[string]string, error) {
	ids := map[string]string{}
	for _, doc := range j.seed {
		tables, _ := parseSeed(doc) // a document that does not parse is refused by putTables
		for _, t := range tables {
			if t.Definition == nil {
				continue
			}
			f, err := seedHandle(ctx, tx, peers, by).Create(resFlow, map[string]any{"name": t.Name})
			if err != nil {
				return nil, fmt.Errorf("policy: the seed flow %s: %w", t.Name, err)
			}
			ids[t.Name] = versionlife.Str(f, "id")
		}
	}
	return ids, nil
}

// putFlows saves the definition of each flow of the seed documents as a draft version of the flow minted for it (ids), then puts it in force
// when every resource it calls has a table in have, the tables of this start; else it stays a draft, for the owner to activate. Its check is
// the flow Hook's, after the tables, so the names it holds exist.
func (j *Judge) putFlows(ctx context.Context, tx model.Tx, peers map[string]model.Resource, ids map[string]string, have map[string]seedTable, by model.Stamp) error {
	for _, doc := range j.seed {
		tables, _ := parseSeed(doc)
		for _, t := range tables {
			if t.Definition == nil {
				continue
			}
			var def any
			if err := wirejson.Unmarshal(t.Definition, &def); err != nil {
				return err
			}
			v, err := seedHandle(ctx, tx, peers, by).Create(resFlowVersion, map[string]any{"flow_id": ids[t.Name], "definition": def})
			if err != nil {
				return fmt.Errorf("policy: the seed flow %s: %w", t.Name, err)
			}
			_, called, err := j.checkFlow(ctx, tx, peers, by, def)
			ready := err == nil
			for _, r := range called {
				_, ok := have[r]
				ready = ready && ok
			}
			if !ready {
				continue // a draft: what it calls has no table of this start
			}
			if _, err := seedHandle(ctx, tx, peers, by).Move(resFlowVersion, versionlife.Str(v, "id"), "activate", nil); err != nil {
				return fmt.Errorf("policy: the seed flow %s: %w", t.Name, err)
			}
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
	req := model.MarkStep(step, model.Request{Resource: resFlowVersion, Op: model.OpCreate, At: model.AtFrom(ctx), Outer: &model.Request{Resource: ResDecision, Op: model.OpCreate}})
	return j.flowCalls(seedCtx(step, tx, peers, by), req, def)
}

// patchSeed is the seed of a later start (18.60 E): each entry of the app's and the modules' documents (never core's own tables, which a
// hand-over puts back) whose stored form no version of its flow or decision holds is saved as a draft. The version in force is never touched,
// and a version the owner discarded is a version still: it is not offered again until the seed changes. A flow is found by its name, and made
// again, with a draft, when none has it (the owner renamed it). The flows go first: a table may name one. An entry whose check or save is
// refused (a table it names that the owners renamed or deleted) is logged and skipped: the owners' data never stops a later start.
func (j *Judge) patchSeed(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp) error {
	for _, flows := range []bool{true, false} {
		for _, doc := range j.seed {
			tables, _ := parseSeed(doc)
			for _, t := range tables {
				var err error
				switch {
				case t.Definition != nil && flows:
					err = j.patchFlow(ctx, tx, peers, by, t)
				case t.Definition == nil && !flows:
					err = j.patchTable(ctx, tx, peers, by, t)
				}
				if err != nil { // the owners' data (a table they renamed or deleted) never stops a later start: the entry is skipped and said
					slog.Warn("policy: a later seed entry is not offered", "entry", t.Name, "error", err)
				}
			}
		}
	}
	return nil
}

func (j *Judge) patchFlow(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp, t seedTable) error {
	var def any
	if err := wirejson.Unmarshal(t.Definition, &def); err != nil {
		return err
	}
	rows, err := tx.List(resFlow, eqQuery("name", t.Name))
	if err != nil {
		return err
	}
	var f model.Record
	if len(rows) == 1 {
		f = rows[0]
	} else if f, err = seedHandle(ctx, tx, peers, by).Create(resFlow, map[string]any{"name": t.Name}); err != nil {
		return fmt.Errorf("policy: the seed flow %s: %w", t.Name, err)
	}
	stored, _, err := j.checkFlow(ctx, tx, peers, by, def)
	if err == nil { // an error is the save's to tell
		if had, err := hasVersion(tx, resFlowVersion, "flow_id", versionlife.Str(f, "id"), "definition", stored); had || err != nil {
			return err
		}
	}
	if _, err := seedHandle(ctx, tx, peers, by).Create(resFlowVersion, map[string]any{"flow_id": versionlife.Str(f, "id"), "definition": def}); err != nil {
		return fmt.Errorf("policy: the seed flow %s: %w", t.Name, err)
	}
	return nil
}

func (j *Judge) patchTable(ctx context.Context, tx model.Tx, peers map[string]model.Resource, by model.Stamp, t seedTable) error {
	const reason = "offered by the start: the seed changed"
	ds, err := tx.List(ResDecision, eqQuery("resource", t.Resource))
	if err != nil {
		return err
	}
	if len(ds) == 1 {
		var doc any
		if err := wirejson.Unmarshal(t.Table, &doc); err != nil {
			return err
		}
		stored, fs, _ := resolveFlowRefs(doc, func(n string) (string, bool) { return j.flowID(seedCtx(ctx, tx, peers, by), n, true) })
		if fs.err() == nil { // a fault is the save's to tell
			if had, err := hasVersion(tx, ResVersion, "decision_id", versionlife.Str(ds[0], "id"), "table", stored); had || err != nil {
				return err
			}
		}
	}
	if _, err := saveVersion(ctx, tx, peers, t, by, reason); err != nil {
		return fmt.Errorf("policy: the seed table of %s: %w", t.Resource, err)
	}
	return nil
}

// hasVersion says a version of the parent (its id under key), in any status, holds want in field.
func hasVersion(tx model.Tx, resource, key, parent, field string, want any) (bool, error) {
	q := eqQuery(key, parent)
	q.Limit = 500
	vs, err := tx.List(resource, q)
	for _, v := range vs {
		if versionlife.SameJSON(v[field], want) {
			return true, nil
		}
	}
	return false, err
}

// parseSeed is the entries of doc, a JSON array in the form of seeds/decisions.json.
func parseSeed(doc []byte) ([]seedTable, error) {
	var tables []seedTable
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&tables); err != nil {
		return nil, fmt.Errorf("policy: the seed tables: %w", err)
	}
	return tables, nil
}

// CheckSeeds refuses the documents of [z0.WithSeed], in the order given, when one resource, or one name, is seeded twice: the error names
// both entries. A document that does not parse is left to the start, which says so.
func CheckSeeds(docs [][]byte) error {
	type entry struct{ name, at string }
	byResource, byName, byFlow := map[string]entry{}, map[string]entry{}, map[string]entry{}
	for i, doc := range docs {
		tables, err := parseSeed(doc)
		if err != nil {
			continue
		}
		for k, t := range tables {
			e := entry{t.Name, fmt.Sprintf("WithSeed %d, entry %d", i+1, k+1)}
			if t.Definition != nil { // a flow name is its own key: a table may carry the same name
				if first, ok := byFlow[t.Name]; ok {
					return fmt.Errorf("WithSeed: the flow %q is given twice, by %s and by %s", t.Name, first.at, e.at)
				}
				byFlow[t.Name] = e
				continue
			}
			if t.Resource != "" {
				if first, ok := byResource[t.Resource]; ok {
					return fmt.Errorf("WithSeed: the resource %q is seeded twice, by %q (%s) and by %q (%s): a resource has one first table", t.Resource, first.name, first.at, e.name, e.at)
				}
				byResource[t.Resource] = e
			}
			if t.Name != "" {
				if first, ok := byName[t.Name]; ok {
					return fmt.Errorf("WithSeed: the name %q is given twice, by the entry of resource %q (%s) and by that of %q (%s)", t.Name, first.name, first.at, t.Resource, e.at)
				}
				byName[t.Name] = entry{t.Resource, e.at}
			}
		}
	}
	return nil
}

// seedReason is the reason of a version the start puts in force with no declaration; with one it is the start of the reason that names it.
const seedReason = "put in force by the start"

// putTables puts the tables of doc (the form of seeds/decisions.json) in force as new versions with the reason given, those of the resources
// keep says (all, when nil).
func (j *Judge) putTables(ctx context.Context, tx model.Tx, peers map[string]model.Resource, doc []byte, keep func(string) bool, by model.Stamp, reason string) error {
	tables, err := parseSeed(doc)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, t := range tables {
		if t.Definition != nil { // a flow: put in force by putFlows, with no resource and no table of its own
			if t.Name == "" || t.Resource != "" || t.Table != nil {
				return fmt.Errorf("policy: the seed tables: a flow has a name and a definition, not name %q resource %q", t.Name, t.Resource)
			}
			continue
		}
		if t.Name == "" || t.Resource == "" || seen[t.Resource] {
			return fmt.Errorf("policy: the seed tables: each has a name and a resource of its own, not name %q resource %q", t.Name, t.Resource)
		}
		seen[t.Resource] = true
		if keep != nil && !keep(t.Resource) {
			continue
		}
		if err := putInForce(ctx, tx, peers, t, by, reason); err != nil {
			return fmt.Errorf("policy: the seed table of %s: %w", t.Resource, err)
		}
	}
	return nil
}

// putInForce adds the table of t as the version in force of the permission table of its resource: a draft version, then its activation, which
// retires the one before and points the decision at it, as the API's activation does (the version's hook checks the table, the handlers'
// Needs run, the queued steps run, the outbox events are the API's). The decision is made, with t's name (with a random tail when a live
// decision holds it), when the resource has none. The writes are core's own declaration's ([engine.SeedDirect]): no rule judges them.
func putInForce(ctx context.Context, tx model.Tx, peers map[string]model.Resource, t seedTable, by model.Stamp, reason string) error {
	v, err := saveVersion(ctx, tx, peers, t, by, reason)
	if err != nil {
		return err
	}
	_, err = seedHandle(ctx, tx, peers, by).Move(ResVersion, versionlife.Str(v, "id"), "activate", nil)
	return err
}

// eqQuery is the first row of a resource whose field is v.
func eqQuery(field, v string) model.Query {
	return model.Query{Filters: []model.Where{{Field: field, Type: model.String, Cmp: model.Eq, Value: v}}, SortField: "created_at", SortType: model.Time, Limit: 1}
}

// saveVersion saves the table of t as a draft version of the decision of its resource, which it makes (under t's name, with a random tail when a
// live decision holds it) when the resource has none.
func saveVersion(ctx context.Context, tx model.Tx, peers map[string]model.Resource, t seedTable, by model.Stamp, reason string) (model.Record, error) {
	name := t.Name
	ds, err := tx.List(ResDecision, eqQuery("resource", t.Resource))
	if err != nil {
		return nil, err
	}
	var d model.Record
	if len(ds) == 1 {
		d = ds[0]
	} else {
		taken, err := tx.List(ResDecision, eqQuery("name", name))
		if err != nil {
			return nil, err
		}
		if len(taken) > 0 {
			name = name[:min(len(name), 54)] + "-" + model.NewID()[:8]
		}
		if d, err = seedHandle(ctx, tx, peers, by).Create(ResDecision, map[string]any{"name": name, "resource": t.Resource}); err != nil {
			return nil, err
		}
	}
	var doc any
	if err := wirejson.Unmarshal(t.Table, &doc); err != nil {
		return nil, err
	}
	return seedHandle(ctx, tx, peers, by).Create(ResVersion, map[string]any{"table": doc, "reason": reason, "decision_id": versionlife.Str(d, "id")})
}
