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
	"net/http"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// seedTables are the first permission tables of the three resources of core's decision tables; "@owners" stands for the owners' ids.
//
//go:embed seeds/decisions.json
var seedTables []byte

// SeedVersion is what `policy force-activate` takes for a version: this engine only puts the seed's tables back.
const SeedVersion = "seed"

// Wiring is what the app serves of the decision tables until core does it itself: POST /decisions/{id}/evaluate and its entry in
// /openapi.json.
func (j *Judge) Wiring() (routes func(http.Handler) http.Handler, docs []byte) {
	return j.routes, evaluateDocs
}

// Start seeds an app that has never had a decision (deleted ones count), and compiles every permission table in force, so that one the
// deploy made invalid is said at start and not at its first request. It returns the resources no table in force rules, sorted.
func (j *Judge) Start(ctx context.Context, tx model.Tx) ([]string, error) {
	ever, err := tx.List(ResDecision, model.Query{IncludeDeleted: true, SortField: "created_at", SortType: model.Time, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(ever) == 0 {
		if len(j.owners) == 0 {
			slog.Warn("policy: no owner (policy.WithOwners, z0.WithDecisionTables): nobody may change the decision tables, and a resource with none is closed")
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
	by := model.Stamp{At: model.AtFrom(ctx)}
	h := sha256.New()
	wrote := false
	if len(j.owners) > 0 {
		owners, err := json.Marshal(j.owners)
		if err != nil {
			return "", err
		}
		if err := j.putTables(tx, bytes.ReplaceAll(seedTables, []byte(`["@owners"]`), owners), reason, by, h); err != nil {
			return "", err
		}
		wrote = true
	}
	if len(j.seed) > 0 {
		if err := j.putTables(tx, j.seed, reason, by, h); err != nil {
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

// putTables puts the tables of doc (the form of seeds/decisions.json) in force as new versions, and adds doc to h.
func (j *Judge) putTables(tx model.Tx, doc []byte, reason string, by model.Stamp, h hash.Hash) error {
	var tables []struct {
		Name     string          `json:"name"`
		Resource string          `json:"resource"`
		Table    json.RawMessage `json:"table"`
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&tables); err != nil {
		return fmt.Errorf("policy: the seed tables: %w", err)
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
	v := model.StampCreate(model.Record{"table": decoded(table), "reason": reason, "status": StatusActive, "decision_id": Str(d, "id")}, by)
	if err := tx.Insert(ResVersion, v); err != nil {
		return err
	}
	nd := maps.Clone(d)
	nd["active_version_id"] = Str(v, "id")
	return tx.Update(ResDecision, model.StampUpdate(d, nd, by))
}
