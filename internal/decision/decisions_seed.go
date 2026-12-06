// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed" // the seed tables
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"log/slog"
	"maps"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/wirejson"
)

// seedTables are the first permission tables of the three resources of core's decision tables; "@owners" stands for the owners' ids.
//
//go:embed seeds/decisions.json
var seedTables []byte

// SeedVersion is what `policy force-activate` takes for a version: this engine only puts the seed's tables back.
const SeedVersion = "seed"

// Start seeds an app that has never had a decision (deleted ones count), and compiles every permission table in force, so that one the
// deploy made invalid is said at start and not at its first request. It returns the resources no table in force rules, sorted.
func (j *Judge) Start(ctx context.Context, tx model.Tx) ([]string, error) {
	ever, err := tx.List(ResDecision, model.Query{IncludeDeleted: true, SortField: "created_at", SortType: model.Time, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(ever) == 0 {
		if len(j.owners) == 0 {
			slog.Warn("policy: no owner (z0.WithDecisionTables, <app> init --owner): nobody may change the decision tables, and a resource with none is closed")
		}
		if _, err := j.Seed(ctx, tx, "policy.seed", "the first tables"); err != nil {
			return nil, err
		}
		if len(j.owners) > 0 {
			slog.Info("policy: the first decision tables are put in force; they are managed by: " + strings.Join(j.owners, ", "))
		}
	}
	return j.untabled(tx)
}

// Force is `policy force-activate -reason TEXT seed`, the way back in of the operator: the seed's tables become new versions in force,
// whatever is in force now. It returns the digest of what it wrote.
func (j *Judge) Force(ctx context.Context, tx model.Tx, version, reason string) (string, error) {
	if version != SeedVersion {
		return "", fmt.Errorf("this engine puts the seed's tables back: the version is %q, not %q", SeedVersion, version)
	}
	if len(j.owners) == 0 {
		return "", errors.New("no owner is named (WithDecisionTables): the seed's tables would let nobody in")
	}
	return j.Seed(ctx, tx, "policy.force_activate", reason)
}

// Seed is the one path of the seed, for the start and `policy force-activate`: core's three tables for the owners (none without an
// owner) and the app's own ([z0.WithSeed]) are each put in force as a new version, through tx and outside every rule and hook, and one row
// of the operator log says so (action, the digest, reason). It returns the digest of what it wrote; "" and no row when there was nothing.
func (j *Judge) Seed(ctx context.Context, tx model.Tx, action, reason string) (string, error) {
	return j.seedFor(ctx, tx, action, reason, j.owners, true)
}

// CanInit says whether `init --owner` may run: it is refused (an error naming the resource) when the permission table of any of core's
// three decision resources is in force. It reads only.
func (j *Judge) CanInit(tx model.Tx) error {
	for _, r := range []string{ResDecision, ResVersion, ResApproval} {
		if _, in, err := inForce(tx, r); err != nil || in {
			if err == nil {
				err = fmt.Errorf("the table of %s is in force: init puts the first tables in force only, and a table changes through the API", r)
			}
			return err
		}
	}
	return nil
}

// Init is `init --owner`: the seed path with the owner the operator named, and not the owners of the options: core's three tables for
// owner, and the app's own ([z0.WithSeed]) too when no decision ever was (the start has not run: it would find decisions and seed nothing),
// as the one row "policy.init" of the operator log. It is refused as CanInit says, in the transaction that writes. It returns the digest.
func (j *Judge) Init(ctx context.Context, tx model.Tx, owner string) (string, error) {
	if err := j.CanInit(tx); err != nil {
		return "", err
	}
	ever, err := tx.List(ResDecision, model.Query{IncludeDeleted: true, SortField: "created_at", SortType: model.Time, Limit: 1})
	if err != nil {
		return "", err
	}
	return j.seedFor(ctx, tx, "policy.init", "init --owner", []string{owner}, len(ever) == 0)
}

// seedFor is Seed with the owners of core's tables and whether the app's own tables go in force too.
func (j *Judge) seedFor(ctx context.Context, tx model.Tx, action, reason string, owners []string, app bool) (string, error) {
	by := model.Stamp{At: model.AtFrom(ctx)}
	h := sha256.New()
	wrote := false
	if len(owners) > 0 {
		list, err := json.Marshal(owners)
		if err != nil {
			return "", err
		}
		if err := j.putTables(tx, bytes.ReplaceAll(seedTables, []byte(`["@owners"]`), list), reason, by, h); err != nil {
			return "", err
		}
		wrote = true
	}
	for _, doc := range j.seed {
		if !app {
			break
		}
		if err := j.putTables(tx, doc, reason, by, h); err != nil {
			return "", err
		}
		wrote = true
	}
	if !wrote {
		return "", nil
	}
	digest := fmt.Sprintf("%x", h.Sum(nil))
	return digest, tx.AppendOperatorLog(model.OperatorLogRow{ID: model.NewID(), At: by.At, Actor: "operator", Kind: "system", Action: action,
		Key: SeedVersion, NewDigest: digest, Reason: reason, RequestID: model.RequestIDFrom(ctx)})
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

// putTables puts the tables of doc (the form of seeds/decisions.json) in force as new versions, and adds doc to h.
func (j *Judge) putTables(tx model.Tx, doc []byte, reason string, by model.Stamp, h hash.Hash) error {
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
		if _, err := CheckDecisionTable(j.cat, t.Resource, t.Table); err != nil {
			return fmt.Errorf("policy: the seed table of %s: %w", t.Resource, err)
		}
		if err := putInForce(tx, t.Name, t.Resource, t.Table, reason, by); err != nil {
			return fmt.Errorf("policy: the seed table of %s: %w", t.Resource, err)
		}
	}
	h.Write(doc)
	return nil
}

// putInForce adds table as the version in force of the permission table of resource, retiring the one before; the decision is made, with
// name (with a random tail when a live decision holds it), when the resource has none.
func putInForce(tx model.Tx, name, resource string, table json.RawMessage, reason string, by model.Stamp) error {
	eq := func(field, v string) model.Query {
		return model.Query{Filters: []model.Where{{Field: field, Type: model.String, Cmp: model.Eq, Value: v}}, SortField: "created_at", SortType: model.Time, Limit: 1}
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
		if err := tx.Insert(ResDecision, d); err != nil {
			return err
		}
	}
	if old := Str(d, "active_version_id"); old != "" {
		v, found, err := tx.Get(ResVersion, old)
		if err != nil {
			return err
		}
		if found && v["status"] == StatusActive {
			retired := maps.Clone(v)
			retired["status"] = StatusRetired
			if err := tx.Update(ResVersion, model.StampUpdate(v, retired, by)); err != nil {
				return err
			}
		}
	}
	var doc any
	if err := wirejson.Unmarshal(table, &doc); err != nil {
		return err
	}
	v := model.StampCreate(model.Record{"table": doc, "reason": reason, "status": StatusActive, "decision_id": Str(d, "id")}, by)
	if err := tx.Insert(ResVersion, v); err != nil {
		return err
	}
	nd := maps.Clone(d)
	nd["active_version_id"] = Str(v, "id")
	return tx.Update(ResDecision, model.StampUpdate(d, nd, by))
}
