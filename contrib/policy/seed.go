// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/lifecycle"
)

// ErrNotEmpty is what [Seed] answers when a version is already in force: the seed writes only on an empty head.
var ErrNotEmpty = errors.New("policy: a version is already in force: the seed writes only on an empty head")

// Seed puts the first document in force, as the system: in the transaction tx (the caller's, SERIALIZABLE, retried on a serialization
// failure) it writes the version, checks it, activates it, and writes a trail row of kind seed and the head. It is a call of the server at
// start, never a row the API writes, and it does nothing but refuse when the head already names a version. The document is read and checked
// against the running catalogue as any version is, and the lock-out test of its meta rows must pass with the principals present (see
// [WithPopulation]): a document nobody present can change is never the first.
func Seed(ctx context.Context, tx pgx.Tx, document []byte, reason string) error {
	doc, err := ParseDocument(document)
	if err != nil {
		return err
	}
	if err := staleTemplates(doc.Templates); err != nil {
		return err
	}
	runningMu.Lock()
	cat := running
	runningMu.Unlock()
	if cat == nil {
		return errors.New("policy: no catalogue: build the schemas with policy.Schemas")
	}
	if err := doc.Validate(cat); err != nil {
		return err
	}
	people, err := present(ctx)
	if err != nil {
		return err
	}
	if err := lifecycle.LockOut(toMeta(doc.Meta), module, people); err != nil {
		return err
	}
	if fs := denyLockOut(cat, doc, people); len(fs) > 0 {
		return errors.New(fs[0].Detail)
	}
	var headID *string
	var active *string
	switch err := tx.QueryRow(ctx, `SELECT id::text, active_id::text FROM policy_head WHERE deleted_at IS NULL FOR UPDATE`).Scan(&headID, &active); {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return err
	case active != nil:
		return ErrNotEmpty
	}
	var trail bool // a head that was emptied by hand is not an empty history: the seed needs no trail row either
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM policy_activations)`).Scan(&trail); err != nil {
		return err
	}
	if trail {
		return ErrNotEmpty
	}
	hash, err := catalogueHash()
	if err != nil {
		return err
	}
	var id, digest string
	if err := tx.QueryRow(ctx, `INSERT INTO policy_versions (id, version, created_at, updated_at, title, reason, document, status)
		VALUES (gen_random_uuid(), 1, now(), now(), 'seed', $1, $2::jsonb, 'draft') RETURNING id::text, digest`, reason, string(document)).Scan(&id, &digest); err != nil {
		return err
	}
	report := fmt.Sprintf(`{"active":"","digest":%q}`, digest)
	if _, err := tx.Exec(ctx, `UPDATE policy_versions SET status = 'checked', report = $2::jsonb, catalogue_hash = $3 WHERE id = $1`, id, report, hash); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE policy_versions SET status = 'active' WHERE id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO policy_activations (id, version, created_at, updated_at, kind, reason, policy_version_id, actor_kind)
		VALUES (gen_random_uuid(), 1, now(), now(), 'seed', $2, $1, 'system')`, id, reason); err != nil {
		return err
	}
	if headID != nil {
		_, err = tx.Exec(ctx, `UPDATE policy_head SET active_id = $1 WHERE id = $2::uuid`, id, *headID)
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO policy_head (id, version, created_at, updated_at, active_id) VALUES (gen_random_uuid(), 1, now(), now(), $1)`, id)
	return err
}
