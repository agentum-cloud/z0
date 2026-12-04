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
	"github.com/jackc/pgx/v5/pgxpool"
)

func isKEK(k []byte) bool  { return len(k) == 32 }
func notKEK(k []byte) bool { return !isKEK(k) }

// rewrapBatch is how many rows one transaction of [Rewrap] reads and seals again.
const rewrapBatch = 100

// The two places that hold a sealed secret, every row of them (a retired or deleted signing key and an unconfirmed factor too). read takes
// the id the batch before ended at and answers the id, the two parts of the additional data of the seal and the sealed value; write
// replaces the value only where it is still the one that was read.
var sealedTables = []struct{ table, name, read, write string }{
	{"public.signing_keys", "signing key",
		`SELECT id::text, kid, alg, private_enc FROM signing_keys WHERE id > $1::uuid ORDER BY id LIMIT $2`,
		`UPDATE signing_keys SET private_enc = $3, version = version + 1, updated_at = now() WHERE id = $1::uuid AND private_enc = $2`},
	{"identity.mfa", "identity.mfa user",
		`SELECT user_id::text, user_id::text, 'totp', sealed FROM identity.mfa WHERE user_id > $1::uuid ORDER BY user_id LIMIT $2`,
		`UPDATE identity.mfa SET sealed = $3 WHERE user_id = $1::uuid AND sealed = $2`},
}

type sealedRow struct{ ID, Name, Kind, Sealed string }

// Rewrap seals every private signing key and every second factor secret that one of previous sealed again, under kek, in SERIALIZABLE
// batches; a row that kek already opens is left alone. It returns how many rows it sealed again and the rows that open with no key given
// (another key, or a row copied from another place), which it does not touch. Nothing left to do is (0, none). Run it only when every
// running module holds kek: a module that has only an older key would go on sealing under it, and could not open what Rewrap wrote. It
// works on the database alone, as `z0identity kek rewrap` does.
func Rewrap(ctx context.Context, pool *pgxpool.Pool, kek []byte, previous ...[]byte) (resealed int, unopened []string, err error) {
	if !isKEK(kek) || slices.ContainsFunc(previous, notKEK) {
		return 0, nil, errors.New("identity: a key encryption key is 32 bytes")
	}
	m := &Module{pool: pool, opt: options{kek: kek, previousKEKs: previous}}
	current := &Module{opt: options{kek: kek}}
	for _, t := range sealedTables {
		var there bool // an application without the provider has no signing_keys
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, t.table).Scan(&there); err != nil {
			return resealed, unopened, fmt.Errorf("identity: rewrap: %w", err)
		}
		if !there {
			continue
		}
		for after, more := "00000000-0000-0000-0000-000000000000", true; more; {
			var rows []sealedRow
			var n int
			var bad []string
			err := m.serializable(ctx, false, func(tx pgx.Tx) error {
				n, bad = 0, nil
				rs, err := tx.Query(ctx, t.read, after, rewrapBatch)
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
					tag, err := tx.Exec(ctx, t.write, r.ID, r.Sealed, sealed)
					if err != nil {
						return err
					}
					n += int(tag.RowsAffected())
				}
				return nil
			})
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
