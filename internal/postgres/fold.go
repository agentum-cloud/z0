// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"strconv"

	"github.com/agentum-cloud/z0/internal/model"
)

// foldBatch is how many rows one transaction of BackfillFolds writes.
const foldBatch = 500

// BackfillFolds writes the folded text of every row that holds a value of a Search field and no folded text yet: the rows that were
// there before the column was, which no write has touched. The prefix search is served after it, so a row is never missing from an answer
// because its text was never folded. It writes only the folded column (not the version, not updated_at), a batch of foldBatch rows to a
// transaction, and is run again by every start, which finds nothing to do once it has run: a value always has a folded text (an empty
// one when the Fold gives nothing), so the rows it leaves are the rows it has not reached.
func (s *Store) BackfillFolds(ctx context.Context) error {
	for _, t := range s.tables {
		fold := t.r.FoldOf()
		for _, f := range t.r.Fields {
			if !f.Search {
				continue
			}
			col, folded := `"`+f.Name+`"`, `"`+f.Name+model.FoldSuffix+`"`
			for done := false; !done; {
				err := s.Do(ctx, func(tx model.Tx) error {
					q := tx.(*pgTx).q
					rows, err := q.Query(ctx, `SELECT "id", `+col+` FROM `+t.name+` WHERE `+col+` IS NOT NULL AND `+folded+` IS NULL ORDER BY "id" LIMIT `+strconv.Itoa(foldBatch))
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
						ids, texts = append(ids, id), append(texts, text)
					}
					rows.Close()
					if err := rows.Err(); err != nil {
						return err
					}
					done = len(ids) < foldBatch
					for i, id := range ids {
						if _, err := q.Exec(ctx, `UPDATE `+t.name+` SET `+folded+` = $1 WHERE "id" = $2`, fold(texts[i]), id); err != nil {
							return err
						}
					}
					return nil
				})
				if err != nil {
					return err
				}
			}
		}
	}
	return nil
}
