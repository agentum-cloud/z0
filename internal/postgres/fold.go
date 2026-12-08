// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"fmt"
	"strconv"
	"sync/atomic"

	"github.com/agentum-cloud/z0/internal/model"
)

// FoldBatch is how many rows one transaction of the backfill writes; zero is 500. A test sets it small so that the loop runs several times.
var FoldBatch atomic.Int64

func foldBatch() int {
	if n := FoldBatch.Load(); n > 0 {
		return int(n)
	}
	return 500
}

// BackfillFolds writes the folded text of every row that holds a value of a Search field and no folded text yet: the rows that were
// there before the column was, which no write has touched. The prefix search is served after it, so a row is never missing from an answer
// because its text was never folded. It writes only the folded column (not the version, not updated_at), a batch of rows to a
// transaction, and is run again by every start, which finds nothing to do once it has run: a value always has a folded text (an empty
// one when the Fold gives nothing), so the rows it leaves are the rows it has not reached. Replicas that start together take different
// rows (a row another holds is skipped), and one that writes the same text twice does no harm.
func (s *Store) BackfillFolds(ctx context.Context) error { return s.fold(ctx, "", false) }

// RefoldFolds writes again the folded text of every row of the resource named, the rows that hold a folded text already included: for an app
// that changed its Fold, or the x/text version the default Fold comes from, since the stored texts are the old ones.
func (s *Store) RefoldFolds(ctx context.Context, resource string) error {
	if _, ok := s.tables[resource]; !ok {
		return fmt.Errorf("no resource %q", resource)
	}
	return s.fold(ctx, resource, true)
}

func (s *Store) fold(ctx context.Context, only string, all bool) error {
	for _, t := range s.tables {
		if only != "" && t.r.Name != only {
			continue
		}
		for _, f := range t.r.Fields {
			if f.Search {
				if err := s.foldField(ctx, t, f, all); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// foldField walks the rows of the table by id, a batch to a transaction: each batch costs its own rows, not the rows done before it.
func (s *Store) foldField(ctx context.Context, t *table, f model.Field, all bool) error {
	fold := t.r.FoldOf()
	col, folded := `"`+f.Name+`"`, `"`+f.Name+model.FoldSuffix+`"`
	todo, changed := ` AND `+folded+` IS NULL`, ``
	if all {
		todo, changed = ``, ` AND t.`+folded+` IS DISTINCT FROM v.f`
	}
	n := foldBatch()
	var last [16]byte // the first id of a batch is after it: a uuid of zeros is no record's
	for done := false; !done; {
		next := last
		err := s.Do(ctx, func(tx model.Tx) error {
			q := tx.(*pgTx).q
			rows, err := q.Query(ctx, `SELECT "id", `+col+` FROM `+t.name+` WHERE `+col+` IS NOT NULL`+todo+` AND "id" > $1 ORDER BY "id" LIMIT `+strconv.Itoa(n)+` FOR UPDATE SKIP LOCKED`, last)
			if err != nil {
				return err
			}
			var ids [][16]byte
			var texts []string
			for rows.Next() {
				var id [16]byte
				var text string
				if err := rows.Scan(&id, &text); err != nil {
					rows.Close()
					return err
				}
				ids, texts = append(ids, id), append(texts, fold(text))
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			done = len(ids) < n
			if len(ids) == 0 {
				return nil
			}
			next = ids[len(ids)-1]
			_, err = q.Exec(ctx, `UPDATE `+t.name+` AS t SET `+folded+` = v.f FROM unnest($1::uuid[], $2::text[]) AS v(id, f) WHERE t."id" = v.id`+changed, ids, texts)
			return err
		})
		if err != nil {
			return err
		}
		last = next
	}
	return nil
}
