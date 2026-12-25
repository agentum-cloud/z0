// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0"
)

func isKEK(k []byte) bool  { return len(k) == 32 }
func notKEK(k []byte) bool { return !isKEK(k) }

// rewrapBatch is how many rows one transaction of rewrap reads and seals again.
const rewrapBatch = 100

// The two places that hold a sealed secret, every row of them (a retired signing key and an unconfirmed factor too). read takes the id the
// batch before ended at and answers the id, the two parts of the additional data of the seal and the sealed value; write replaces the value
// only where it is still the one that was read. A row of a resource goes through the engine as a patch of the module (engine: its Hook seals the
// value again), so it has no write; the other is a private table of the module.
var sealedTables = []struct {
	table, name, read, write string
	engine                   string // the resource whose patch seals again, "" for a private table
}{
	{"public.signing_keys", "signing key",
		`SELECT id::text, kid, alg, private_enc FROM signing_keys WHERE id > $1::uuid AND deleted_at IS NULL ORDER BY id LIMIT $2`, "", "signing_key"},
	{"identity.mfa", "identity.mfa user",
		`SELECT user_id::text, user_id::text, 'totp', sealed FROM identity.mfa WHERE user_id > $1::uuid ORDER BY user_id LIMIT $2`,
		`UPDATE identity.mfa SET sealed = $3 WHERE user_id = $1::uuid AND sealed = $2`, ""},
}

type sealedRow struct{ ID, Name, Kind, Sealed string }

// rewrap seals every private signing key and every second factor secret that one of the previous key encryption keys of the module
// ([WithPreviousKeyEncryptionKeys]) sealed again, under its current one ([WithKeyEncryptionKey]), in SERIALIZABLE batches; a row that the
// current key already opens is left alone. It returns how many rows it sealed again and the rows that open with no key given (another key, or
// a row copied from another place), which it does not touch. Nothing left to do is (0, none). The start of the app runs it when a previous key is
// given (a job: its writes are retried for startupBudget); run it only when every running module holds the current key: a module that has only
// an older key would go on sealing under it, and could not open what rewrap wrote. It is no public method: a TOTP secret is credential material,
// and a signing key reseals through its own action rewrap.
//
// A signing key is written as the module through the engine ([z0.AsHandler]): a patch of the key, judged by the rows of the app (docs/identity.md
// "The rows the module needs"), with the Hook of the key, a new version and an outbox row for each key; ctx is the context of an app
// ([z0.App.Context]). A key row that was deleted by hand (the key table refuses a delete) is not patched and not read: nothing can use it. The
// second factors are the module's private table, written in the same way as before. A module without the provider reads no signing key.
func (m *Module) rewrap(ctx context.Context) (resealed int, unopened []string, err error) {
	if !isKEK(m.opt.kek) || slices.ContainsFunc(m.opt.previousKEKs, notKEK) {
		return 0, nil, errors.New("identity: a key encryption key is 32 bytes")
	}
	current := &Module{opt: options{kek: m.opt.kek}}
	for _, t := range sealedTables {
		var there bool // an application without the provider has no signing_keys
		if err := m.pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, t.table).Scan(&there); err != nil {
			return resealed, unopened, fmt.Errorf("identity: rewrap: %w", err)
		}
		if !there || t.engine != "" && !m.provider() {
			continue
		}
		for after, more := "00000000-0000-0000-0000-000000000000", true; more; {
			var rows []sealedRow
			var n int
			var bad []string
			// batch reads one batch of rows with q and seals again each that only a previous key opens, by write.
			batch := func(c context.Context, q pgx.Tx, write func(r sealedRow, sealed string) (int64, error)) error {
				n, bad = 0, nil
				rs, err := q.Query(c, t.read, after, rewrapBatch)
				if err != nil {
					return err
				}
				if rows, err = pgx.CollectRows(rs, pgx.RowToStructByPos[sealedRow]); err != nil {
					return err
				}
				for _, r := range rows {
					if _, err := current.open(r.Name, r.Kind, r.Sealed); err == nil {
						continue
					}
					plain, err := m.open(r.Name, r.Kind, r.Sealed)
					if err != nil {
						bad = append(bad, t.name+" "+r.Name)
						continue
					}
					sealed, err := m.seal(r.Name, r.Kind, plain)
					if err != nil {
						return err
					}
					done, err := write(r, sealed)
					if err != nil {
						return err
					}
					n += int(done)
				}
				return nil
			}
			if t.engine != "" {
				err = z0.Do(m.signing(ctx), z0.AsHandler(m.self), func(tx z0.Tx) error {
					return batch(tx.Context(), tx.SQL(), func(r sealedRow, _ string) (int64, error) { // the Hook of the key seals it again
						_, err := tx.Action(t.engine, r.ID, "rewrap", nil)
						return 1, err
					})
				}, z0.RetryFor(startupBudget)) // a deadlock is reported after deadlock_timeout: see startupBudget
			} else {
				err = m.serializableWithin(ctx, startupBudget, false, func(tx pgx.Tx) error {
					return batch(ctx, tx, func(r sealedRow, sealed string) (int64, error) {
						tag, err := tx.Exec(ctx, t.write, r.ID, r.Sealed, sealed)
						return tag.RowsAffected(), err
					})
				})
			}
			var pe *pgconn.PgError
			if errors.As(err, &pe) && pe.Code == "23000" {
				return resealed, unopened, fmt.Errorf("identity: rewrap: apply %s of identity.Migrations() first: %w", newestMigration, err)
			}
			if err != nil {
				return resealed, unopened, fmt.Errorf("identity: rewrap: %w", err)
			}
			resealed, unopened = resealed+n, append(unopened, bad...)
			if more = len(rows) == rewrapBatch; more {
				after = rows[len(rows)-1].ID
			}
		}
	}
	return resealed, unopened, nil
}
