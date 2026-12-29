// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// rewrapBatch is how many rows one transaction of Rewrap reads and seals again.
const rewrapBatch = 100 //mutant:equivalent const-swap the size of a batch bounds one transaction only: any size seals the same values (TestRewrapGoesThroughEveryBatch crosses batches)

// Rewrap seals again under the current key every Secret value that a previous key sealed, in every table of the store that has a Secret
// field (the schema names them: core's approval_request too, no list of a module), every row present at its start, deleted ones included (a
// restore reads them). Each value opens with the AAD of its own row and is sealed again with the same AAD, a fresh nonce under the current key;
// the update sets that column alone, only where it still holds the seal read (0 rows: a writer changed it since, and its value stands), so it
// moves no version, writes no outbox row, and leaves no audit row (the audit trigger leaves a Secret out). A value that opens under no key given
// (another key, or a seal moved from another address) is counted in unopened, by its address, and left as it is. A batch is one SERIALIZABLE
// transaction, run again on 40001 (Run). It is safe to run again, and while the app serves.
// Law: Sealed.rewrap_complete
func (s *Store) Rewrap(ctx context.Context) (resealed int, unopened []string, err error) {
	// Law: Sealed.rewrap_vs_rotate
	if s.Keys == nil {
		return 0, nil, model.ErrNoKEK
	}
	for _, name := range slices.Sorted(maps.Keys(s.tables)) {
		t := s.tables[name]
		if len(t.sealed) == 0 || t.r.ReadOnly {
			continue
		}
		cols := []string{`"id"`}
		for _, c := range t.sealed {
			cols = append(cols, `"`+c.f.Name+`"`)
		}
		pool, options := s.pool, RunOptions{}
		if s.Protected() && name == model.ResApprovalRequest {
			pool, options.control = s.control, true
		}
		read := "SELECT " + strings.Join(cols, ", ") + " FROM " + t.name + ` WHERE "id" > $1 ORDER BY "id" LIMIT $2`
		for after, more := [16]byte{}, true; more; {
			var n, seen int
			var bad []string
			var last [16]byte
			err := Run(ctx, pool, options, func(tx pgx.Tx) error {
				n, seen, bad = 0, 0, nil
				rows, err := tx.Query(ctx, read, after, rewrapBatch)
				if err != nil {
					return err
				}
				var got [][]any
				for rows.Next() {
					vals, err := rows.Values()
					if err != nil {
						rows.Close()
						return err
					}
					got = append(got, vals)
				}
				rows.Close()
				if err := rows.Err(); err != nil {
					return err
				}
				seen = len(got)
				for _, vals := range got {
					raw, _ := vals[0].([16]byte)
					last = raw
					id := model.UUIDText(raw)
					for i, c := range t.sealed {
						old, ok := vals[i+1].(string)
						if !ok { // NULL: nothing sealed
							continue
						}
						plain, current, err := s.Keys.Open(t.r.Name, c.f.Name, id, old)
						if err != nil { // its address, never its value
							bad = append(bad, t.r.Name+"."+c.f.Name+" "+id)
							continue
						}
						if current {
							continue
						}
						fresh, err := s.Keys.Seal(t.r.Name, c.f.Name, id, plain)
						if err != nil {
							return err
						}
						if s.RewrapStep != nil {
							s.RewrapStep(t.r.Name, c.f.Name, id)
						}
						tag, err := tx.Exec(ctx, "UPDATE "+t.name+` SET "`+c.f.Name+`" = $1 WHERE "id" = $2 AND "`+c.f.Name+`" = $3`, fresh, raw, old)
						if err != nil {
							return err
						}
						n += int(tag.RowsAffected())
					}
				}
				return nil
			})
			if err != nil {
				if _, ok := errors.AsType[*pgconn.ConnectError](err); ok && options.control {
					return resealed, unopened, errors.New("rewrap: control connection failed")
				}
				return resealed, unopened, fmt.Errorf("postgres: rewrap of %s: %w", t.r.Name, err)
			}
			resealed, unopened = resealed+n, append(unopened, bad...)
			more, after = seen == rewrapBatch, last
		}
	}
	return resealed, unopened, nil
}
