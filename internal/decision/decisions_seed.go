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
	if len(owners) == 0 {
		if len(ever) > 0 {
			return false, false, nil
		}
		slog.Warn("policy: no owner (Z0_OWNER, <app> init --owner): nobody may change the decision tables, and a resource with none is closed")
		return false, false, j.putSeed(ctx, tx, peers, nil, by, seedReason)
	}
	list, err := json.Marshal(owners)
	if err != nil {
		return false, false, err
	}
	sum := sha256.Sum256(list)
	row := model.OwnerRow{ID: model.NewID(), Owners: string(list), OwnersKey: hex.EncodeToString(sum[:]), RequestID: model.RequestIDFrom(ctx)}
	if inserted, last, err = tx.DeclareOwners(row); err != nil || !inserted {
		return false, last, err
	}
	reason := fmt.Sprintf("%s by the declaration of the owners %s (request %s)", seedReason, row.OwnersKey, row.RequestID)
	// The app's own tables: all of them when no decision ever was; on a hand-over only those of core's resources, put back in force from the
	// code (an edit of them through the API ends with the set that made it), the others left as they are (D9).
	seeded, core := resourcesOf(j.seed...), resourcesOf(seedTables)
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
	if err := discardDrafts(ctx, tx, peers[ResVersion], by); err != nil {
		return false, false, err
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
			out[t.Resource] = t
		}
	}
	return out
}

// discardDrafts discards every draft version, as the API's discard does (status discarded, the event of the move): a draft written under
// the owners before a declaration, and the approvals of it, never activate after it (D4). A version kept row stays, so its id is never reused.
// Flow versions have no approval. The loop ends because a discarded version leaves the list of drafts.
func discardDrafts(ctx context.Context, tx model.Tx, r model.Resource, by model.Stamp) error {
	drafts := model.Query{Filters: []model.Where{{Field: "status", Type: model.String, Cmp: model.Eq, Value: versionlife.StatusDraft}}, SortField: "created_at", SortType: model.Time, Limit: 500}
	for {
		live, err := tx.List(ResVersion, drafts)
		if err != nil || len(live) == 0 {
			return err
		}
		for _, v := range live {
			next := maps.Clone(v)
			next["status"] = versionlife.StatusDiscarded
			next = model.StampUpdate(v, next, by)
			if err := tx.Update(ResVersion, next); err != nil {
				return err
			}
			if err := engine.Emit(ctx, tx, r, model.OpPatch, "discard", v, next, by); err != nil {
				return err
			}
		}
	}
}

// seedTable is one entry of a seed document.
type seedTable struct {
	Name     string          `json:"name"`
	Resource string          `json:"resource"`
	Table    json.RawMessage `json:"table"`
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
	byResource, byName := map[string]entry{}, map[string]entry{}
	for i, doc := range docs {
		tables, err := parseSeed(doc)
		if err != nil {
			continue
		}
		for k, t := range tables {
			e := entry{t.Name, fmt.Sprintf("WithSeed %d, entry %d", i+1, k+1)}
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
		if t.Name == "" || t.Resource == "" || seen[t.Resource] {
			return fmt.Errorf("policy: the seed tables: each has a name and a resource of its own, not name %q resource %q", t.Name, t.Resource)
		}
		seen[t.Resource] = true
		if keep != nil && !keep(t.Resource) {
			continue
		}
		if _, err := saved(CheckDecisionTable(j.cat, t.Resource, t.Table)); err != nil {
			return fmt.Errorf("policy: the seed table of %s: %w", t.Resource, err)
		}
		if err := putInForce(ctx, tx, peers, t, by, reason); err != nil {
			return fmt.Errorf("policy: the seed table of %s: %w", t.Resource, err)
		}
	}
	return nil
}

// putInForce adds the table of t as the version in force of the permission table of its resource, retiring the one before; the decision is
// made, with t's name (with a random tail when a live decision holds it), when the resource has none. Each write emits its event, as the
// same write through the API would.
func putInForce(ctx context.Context, tx model.Tx, peers map[string]model.Resource, t seedTable, by model.Stamp, reason string) error {
	name, resource := t.Name, t.Resource
	eq := func(field, v string) model.Query {
		return model.Query{Filters: []model.Where{{Field: field, Type: model.String, Cmp: model.Eq, Value: v}}, SortField: "created_at", SortType: model.Time, Limit: 1}
	}
	write := func(res string, op model.Op, move string, old, rec model.Record) error {
		var err error
		if old == nil {
			err = tx.Insert(res, rec)
		} else {
			err = tx.Update(res, rec)
		}
		if err != nil {
			return err
		}
		return engine.Emit(ctx, tx, peers[res], op, move, old, rec, by)
	}
	ds, err := tx.List(ResDecision, eq("resource", resource))
	if err != nil {
		return err
	}
	var d model.Record
	if len(ds) == 1 {
		d = ds[0]
	} else {
		taken, err := tx.List(ResDecision, eq("name", name))
		if err != nil {
			return err
		}
		if len(taken) > 0 {
			name = name[:min(len(name), 54)] + "-" + model.NewID()[:8]
		}
		d = model.StampCreate(model.Record{"name": name, "resource": resource}, by)
		if err := write(ResDecision, model.OpCreate, "", nil, d); err != nil {
			return err
		}
	}
	if old := versionlife.Str(d, "active_version_id"); old != "" {
		v, found, err := tx.Get(ResVersion, old)
		if err != nil {
			return err
		}
		if found && v["status"] == versionlife.StatusActive {
			retired := maps.Clone(v)
			retired["status"] = versionlife.StatusRetired
			if err := write(ResVersion, model.OpPatch, "retire", v, model.StampUpdate(v, retired, by)); err != nil {
				return err
			}
		}
	}
	var doc any
	if err := wirejson.Unmarshal(t.Table, &doc); err != nil {
		return err
	}
	v := model.StampCreate(model.Record{"table": doc, "reason": reason, "status": versionlife.StatusActive, "decision_id": versionlife.Str(d, "id")}, by)
	if err := write(ResVersion, model.OpCreate, "", nil, v); err != nil {
		return err
	}
	nd := maps.Clone(d)
	nd["active_version_id"] = versionlife.Str(v, "id")
	return write(ResDecision, model.OpPatch, "", d, model.StampUpdate(d, nd, by))
}
