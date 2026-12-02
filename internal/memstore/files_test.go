// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package memstore_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/storagetest"
)

// the memory storage passes the contract of z0/storagetest
func TestFilesMemory(t *testing.T) {
	storagetest.Run(t, func(*testing.T) (storagetest.Storage, func() string) { return memstore.NewFiles(), nil })
}
