// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed" // the seed tables
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// seedTables are the first permission tables of the three resources of [Decisions]; "@owners" stands for the ids of [WithOwners].
//
//go:embed seeds/decisions.json
var seedTables []byte

// seedVersion is what `policy force-activate` takes for a version: this engine only puts the seed's tables back.
const seedVersion = "seed"

// WithOwners names the actor ids the first tables of [Decisions] let manage the decision tables: they are put in force at start while the
// app has no decision, and again by `policy force-activate`. Empty ids are dropped; with none left nothing is seeded. Experimental.
func WithOwners(ids ...string) CatalogueOption {
	return func(o *catalogueOptions) {
		for _, id := range ids {
			if strings.TrimSpace(id) != "" { // the actor id of nobody is empty: it owns nothing
				o.owners = append(o.owners, id)
			}
		}
	}
}

// WithSeedFile names a file with the first permission tables of the app's own resources, for [Decisions]: a JSON list of
// {"name","resource","table"}, one per resource, in which ["@owners"] stands for the ids of [WithOwners]. It is read at start, relative to
// the working directory, only while the app has no decision, and after the module's own tables, so that a table it has for one of those
// resources wins. A file that cannot be read or has a fault stops the start. Experimental.
func WithSeedFile(path string) CatalogueOption {
	return func(o *catalogueOptions) { o.seedFile = path }
}

// putTables puts the tables of file (the form of seeds/decisions.json) in force as new versions, in the transaction tx and as the system.
// It returns the digest of what it wrote.
func (j *judge) putTables(ctx context.Context, tx pgx.Tx, file []byte, reason string) (string, error) {
	owners, err := json.Marshal(j.owners)
	if err != nil {
		return "", err
	}
	if len(j.owners) == 0 {
		owners = []byte("[]") // never null
	}
	doc := bytes.ReplaceAll(file, []byte(`["@owners"]`), owners)
	var tables []struct {
		Name     string          `json:"name"`
		Resource string          `json:"resource"`
		Table    json.RawMessage `json:"table"`
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&tables); err != nil {
		return "", fmt.Errorf("policy: the seed tables: %w", err)
	}
	seen := map[string]bool{}
	for _, t := range tables {
		if t.Name == "" || t.Resource == "" || seen[t.Resource] {
			return "", fmt.Errorf("policy: the seed tables: each has a name and a resource of its own, not name %q resource %q", t.Name, t.Resource)
		}
		seen[t.Resource] = true
		if _, err := checkDecisionTable(runningCatalogue(), t.Resource, t.Table); err != nil {
			return "", fmt.Errorf("policy: the seed table of %s: %w", t.Resource, err)
		}
		if err := putInForce(ctx, tx, t.Name, t.Resource, string(t.Table), reason); err != nil {
			return "", fmt.Errorf("policy: the seed table of %s: %w", t.Resource, err)
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256(doc)), nil
}

// putInForce adds table as the version in force of the permission table of resource, retiring the one before; the decision is made, with
// name (with a random tail when a live decision holds it), when the resource has none.
func putInForce(ctx context.Context, tx pgx.Tx, name, resource, table, reason string) error {
	var id string
	var old *string
	err := tx.QueryRow(ctx, `SELECT id::text, active_version_id FROM decisions WHERE resource = $1 AND deleted_at IS NULL FOR UPDATE`, resource).Scan(&id, &old)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `INSERT INTO decisions (id, version, created_at, updated_at, created_kind, name, resource)
			VALUES (gen_random_uuid(), 1, now(), now(), 'system',
			CASE WHEN EXISTS (SELECT 1 FROM decisions WHERE name = $1 AND deleted_at IS NULL) THEN left($1, 54) || '-' || left(gen_random_uuid()::text, 8) ELSE $1 END,
			$2) RETURNING id::text`, name, resource).Scan(&id)
	}
	if err != nil {
		return err
	}
	if old != nil {
		if _, err := tx.Exec(ctx, `UPDATE decision_versions SET status = $2, version = version + 1, updated_at = now() WHERE id::text = $1 AND status = $3`,
			*old, StatusRetired, StatusActive); err != nil {
			return err
		}
	}
	var version string
	if err := tx.QueryRow(ctx, `INSERT INTO decision_versions (id, version, created_at, updated_at, created_kind, "table", reason, status, decision_id)
		VALUES (gen_random_uuid(), 1, now(), now(), 'system', $1::jsonb, $2, $3, $4) RETURNING id::text`, table, reason, StatusActive, id).Scan(&version); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE decisions SET active_version_id = $2, version = version + 1, updated_at = now() WHERE id::text = $1`, id, version)
	return err
}

// seed puts the first tables in force while the app has never had a decision; later starts leave what is there.
func (j *judge) seed(ctx context.Context, tx pgx.Tx) error {
	var used bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM decisions)`).Scan(&used); err != nil || used {
		return err
	}
	if len(j.owners) == 0 {
		slog.Warn("policy: no owner (policy.WithOwners): nobody may change the decision tables, and a resource with none is closed")
	} else {
		if _, err := j.putTables(ctx, tx, seedTables, "the first tables"); err != nil {
			return err
		}
		slog.Info("policy: the first decision tables are put in force; they are managed by: " + strings.Join(j.owners, ", "))
	}
	if j.seedFile == "" {
		return nil
	}
	file, err := os.ReadFile(j.seedFile)
	if err != nil {
		return fmt.Errorf("policy: the seed file: %w", err)
	}
	_, err = j.putTables(ctx, tx, file, "the first tables, from "+j.seedFile)
	return err
}

// force is `policy force-activate -reason TEXT seed`, the way back in of the operator: the seed's three tables become new versions in
// force, whatever is in force now. Other tables stay.
func (j *judge) force(ctx context.Context, tx pgx.Tx, version, reason string) (z0.OperatorEntry, error) {
	if version != seedVersion {
		return z0.OperatorEntry{}, fmt.Errorf("this engine puts the seed's tables back: the version is %q, not %q", seedVersion, version)
	}
	if len(j.owners) == 0 {
		return z0.OperatorEntry{}, errors.New("no owner is named (policy.WithOwners): the seed's tables would let nobody in")
	}
	digest, err := j.putTables(ctx, tx, seedTables, reason)
	if err != nil {
		return z0.OperatorEntry{}, err
	}
	slog.Warn("policy: force-activate put the seed's tables back in force; they are managed by: " + strings.Join(j.owners, ", "))
	return z0.OperatorEntry{Action: "policy.force_activate", Key: seedVersion, NewDigest: digest}, nil
}
