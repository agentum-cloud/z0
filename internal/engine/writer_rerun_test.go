// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// failOnce fails the first Insert of a line as a 40001 does.
type failOnce struct {
	model.Tx
	failed *bool
}

func (f failOnce) Insert(resource string, rec model.Record) error {
	if resource == "line" && !*f.failed {
		*f.failed = true
		return errSerialization
	}
	return f.Tx.Insert(resource, rec)
}

// A write the database asks to run again builds its queue anew: the run that fails leaves nothing, the second stores the head and its
// one line, once.
func TestAWriteRunAgainAfterA40001WritesItsLineOnce(t *testing.T) {
	t.Parallel()
	head := model.Resource{Name: "head", Plural: "heads", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
	head.Hook = func(ctx context.Context, _ model.Request, rec map[string]any) error {
		_, err := model.WriterFrom(ctx).Create("line", map[string]any{"n": "a"})
		return err
	}
	line := model.Resource{Name: "line", Plural: "lines", Fields: []model.Field{{Name: "n", Type: model.String, Optional: true}}}
	rs := model.Link([]model.Resource{head, line})
	st := testdb.NewStore(t, rs...)
	failed := false
	run := func() error {
		return st.Do(t.Context(), func(tx model.Tx) error {
			_, err := engine.OpCreate(t.Context(), failOnce{tx, &failed}, rs[0], model.Record{}, model.Stamp{})
			return err
		})
	}
	if err := run(); !errors.Is(err, errSerialization) {
		t.Fatalf("first run: %v, want the 40001 as it is", err)
	}
	if err := run(); err != nil {
		t.Fatalf("second run: %v", err)
	}
	_ = st.Do(t.Context(), func(tx model.Tx) error {
		for _, name := range []string{"head", "line"} {
			if got, _ := tx.List(name, model.Query{SortField: "created_at", SortType: model.Time, Limit: 10}); len(got) != 1 {
				t.Errorf("%d %ss stored, want 1", len(got), name)
			}
		}
		return nil
	})
}
