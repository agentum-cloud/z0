// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"strconv"
	"sync/atomic"
	"time"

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
// because its text was never folded. It writes only the folded column (not the version, not updated_at; a GeneratedAs fold, which is in the
// body, bumps the version of each row it changes, so no ETag names two bodies; no outbox row, as a migration that changes rows writes none),
// a batch of rows to a transaction, and is run again by every start, which finds nothing to do once it has run: a value always has a folded text (an empty
// one when the Fold gives nothing), so the rows it leaves are the rows it has not reached. Replicas that start together begin at different
// ids, and one that writes the same text twice does no harm.
// A GeneratedAs fold is filled the same way: rules read it as the fold of its field (a get row, $old, review L3), and the migration that
// changes the field it reads, or makes a plain column (values a client wrote) the fold, sets the column NULL (migrate's staleFolds), so the
// start that follows folds every row again and the starts after it fold only the rows still NULL (review 18.61 L6). A change of the app's
// Fold is RefoldFolds's.
func (s *Store) BackfillFolds(ctx context.Context) error { return s.fold(ctx, "", false) }

// RefoldFolds writes again the folded text of every row of the resource named, the rows that hold a folded text already included, and the
// column of each GeneratedAs fold: for an app that changed its Fold, or the x/text version the default Fold comes from, since the stored
// texts are the old ones.
func (s *Store) RefoldFolds(ctx context.Context, resource string) error {
	if _, ok := s.tables[resource]; !ok {
		return fmt.Errorf("no resource %q", resource)
	}
	return s.fold(ctx, resource, true)
}

// fold walks the tables. Another replica that folds the same rows makes a batch lose to it (40001: the scans of the two read the same range
// of rows, which SERIALIZABLE counts as a conflict whoever starts where), and the winner's rows are done for the loser: so the walk is run
// again, after a pause, until it has no conflict, up to foldAttempts times.
func (s *Store) fold(ctx context.Context, only string, all bool) (err error) {
	for attempt := 0; attempt < foldAttempts; attempt++ {
		if err = s.foldTables(ctx, only, all); !errors.Is(err, model.ErrContention) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(100+mrand.IntN(300)) * time.Millisecond): // #nosec G404 -- a pause between retries, not a secret
		}
	}
	return err
}

// foldAttempts is how many times a walk that loses to another replica is run again.
const foldAttempts = 60

func (s *Store) foldTables(ctx context.Context, only string, all bool) error {
	for _, t := range s.tables {
		if only != "" && t.r.Name != only {
			continue
		}
		for _, f := range t.r.Fields {
			if f.Search || f.FoldFrom != "" {
				if err := s.foldField(ctx, t, f, all); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// foldField walks the rows of the table by id, a batch to a transaction: each batch costs its own rows, not the rows done before it. The
// walk starts at a random id and wraps round, so replicas that start together mostly write different rows (it does not stop their batches
// from conflicting: fold runs the walk again for that).
func (s *Store) foldField(ctx context.Context, t *table, f model.Field, all bool) error {
	var start, top [16]byte
	if _, err := rand.Read(start[:]); err != nil {
		return err
	}
	for i := range top {
		top[i] = 0xff
	}
	if err := s.foldRange(ctx, t, f, all, start, top); err != nil {
		return err
	}
	return s.foldRange(ctx, t, f, all, [16]byte{}, start)
}

// foldRange folds the rows with an id after after and up to upTo (a uuid of zeros is no record's): the field into its folded text, or, of a
// GeneratedAs fold, the field it reads into its own column. All, it takes every row whose fold may differ, an empty field whose folded
// column holds a text included (its fold is NULL, as Values writes it), and writes only those whose fold differs.
func (s *Store) foldRange(ctx context.Context, t *table, f model.Field, all bool, after, upTo [16]byte) error {
	fold := t.r.FoldOf()
	col, folded, set := `"`+f.Name+`"`, `"`+f.Name+model.FoldSuffix+`"`, ``
	if f.FoldFrom != "" { // a field of the record, unlike a Search's folded text: its change is a new version, so a cached ETag is not the new body
		col, folded, set = `"`+f.FoldFrom+`"`, `"`+f.Name+`"`, `, "version" = t."version" + 1`
	}
	todo, changed := ` AND `+col+` IS NOT NULL AND `+folded+` IS NULL`, ``
	if all {
		todo, changed = ` AND (`+col+` IS NOT NULL OR `+folded+` IS NOT NULL)`, ` AND t.`+folded+` IS DISTINCT FROM v.f`
	}
	n := foldBatch()
	last := after
	for done := false; !done; {
		next := last
		err := s.Do(ctx, func(tx model.Tx) error {
			q := tx.(*pgTx).q
			rows, err := q.Query(ctx, `SELECT "id", `+col+` FROM `+t.name+` WHERE "id" > $1 AND "id" <= $2`+todo+` ORDER BY "id" LIMIT `+strconv.Itoa(n), last, upTo)
			if err != nil {
				return err
			}
			var ids [][16]byte
			var texts []*string
			for rows.Next() {
				var id [16]byte
				var text *string
				if err := rows.Scan(&id, &text); err != nil {
					rows.Close()
					return err
				}
				if text != nil {
					text = new(fold(*text))
				}
				ids, texts = append(ids, id), append(texts, text)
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
			_, err = q.Exec(ctx, `UPDATE `+t.name+` AS t SET `+folded+` = v.f`+set+` FROM unnest($1::uuid[], $2::text[]) AS v(id, f) WHERE t."id" = v.id`+changed, ids, texts)
			return err
		})
		if err != nil {
			return err
		}
		last = next
	}
	return nil
}
