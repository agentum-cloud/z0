// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package memstore_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/storetest"
)

func newMemory(t *testing.T, rs []model.Resource) model.Store { return memstore.New(rs...) }

func TestMemoryStore(t *testing.T)          { storetest.Run(t, newMemory) }
func TestMemoryOutbox(t *testing.T)         { storetest.RunOutbox(t, newMemory) }
func TestMemoryRunner(t *testing.T)         { storetest.RunRunner(t, newMemory) }
func TestMemoryStoreAPI(t *testing.T)       { storetest.RunAPI(t, newMemory) }
func TestMemoryStorePolicyAPI(t *testing.T) { storetest.RunPolicyAPI(t, newMemory) }
func TestCreatedKindVia(t *testing.T)       { storetest.RunCreatedKindVia(t, newMemory) }
func TestMatchReadsInTx(t *testing.T)       { storetest.MatchReadsInTx(t, newMemory) }
func TestMatchReaderIsReadOnly(t *testing.T) {
	storetest.MatchReaderIsReadOnly(t, newMemory)
}
func TestMatchRerunsOnRetry(t *testing.T) { storetest.MatchRerunsOnRetry(t, newMemory) }

// TestMemoryStoreRunsAgain: the API holds when every write runs twice, as a retried PostgreSQL transaction does.
func TestMemoryStoreRunsAgain(t *testing.T) {
	storetest.RunAPI(t, func(t *testing.T, rs []model.Resource) model.Store { return storetest.Rerun(memstore.New(rs...)) })
}

// TestUnknownResource: a Store knows only the resources it was made for, as the PostgreSQL Store does.
func TestUnknownResource(t *testing.T) {
	s := memstore.New(model.Resource{Name: "Known"})
	err := s.View(context.Background(), func(tx model.Tx) error {
		_, _, err := tx.Get("Nope", "x")
		return err
	})
	if err == nil {
		t.Error("a read of an unknown resource did not fail")
	}
	if err := s.Do(context.Background(), func(tx model.Tx) error { return tx.Insert("Nope", model.Record{"id": "x"}) }); err == nil {
		t.Error("a write to an unknown resource did not fail")
	}
}

func TestMemoryFiles(t *testing.T)     { storetest.RunFiles(t, newMemory) }
func TestMemoryFileClaim(t *testing.T) { storetest.RunFileClaim(t, newMemory) }
func TestMemoryFileServe(t *testing.T) { storetest.RunFileServe(t, newMemory) }

func TestMemoryFileSweep(t *testing.T) { storetest.RunFileSweep(t, newMemory) }

// TestPathDepthOfTheContext: K of a path is what the context of the read says (Path.pathK_exact): a chain of K steps is computed, one of
// K + 1 is not.
func TestPathDepthOfTheContext(t *testing.T) {
	folder := model.Resource{Name: "folder", Plural: "folders", Fields: []model.Field{{Name: "parent", Type: model.Ref, Target: "folder", Optional: true}}}
	s := memstore.New(folder)
	memstore.PathDepth(s, func(ctx context.Context) int { return ctx.Value(depthKey{}).(int) })
	var ids []string
	for i := range 5 {
		rec := model.NewRecord(model.Record{}, model.Stamp{At: time.Date(2026, 12, 5, 0, 0, i, 0, time.UTC)})
		if i > 0 {
			rec["parent"] = ids[i-1]
		}
		ids = append(ids, rec["id"].(string))
		if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("folder", rec) }); err != nil {
			t.Fatal(err)
		}
	}
	for k, want := range map[int]bool{4: true, 3: false, 8: true} {
		var ok bool
		err := s.View(context.WithValue(t.Context(), depthKey{}, k), func(tx model.Tx) (err error) {
			_, ok, err = tx.Members(&model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: "folder", Field: "parent",
				Args: []*model.Expr{{Op: model.ExprLit, Type: model.Ref, Value: ids[4]}}})
			return err
		})
		if err != nil || ok != want {
			t.Errorf("K = %d: computed %v (%v), want %v", k, ok, err, want)
		}
	}
}

type depthKey struct{}
