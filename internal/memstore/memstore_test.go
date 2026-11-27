// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package memstore_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/storetest"
)

func newMemory(t *testing.T, rs []model.Resource) model.Store { return memstore.New(rs...) }

func TestMemoryStore(t *testing.T)    { storetest.Run(t, newMemory) }
func TestMemoryStoreAPI(t *testing.T) { storetest.RunAPI(t, newMemory) }
