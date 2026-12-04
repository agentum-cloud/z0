// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package memstore_test

import (
	"context"
	"testing"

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
