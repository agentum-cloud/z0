package z0_test

import (
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/storetest"
)

func newMemory(t *testing.T, rs []z0.Resource) z0.Store { return z0.NewMemoryStore(rs...) }

func TestMemoryStore(t *testing.T)    { storetest.Run(t, newMemory) }
func TestMemoryStoreAPI(t *testing.T) { storetest.RunAPI(t, newMemory) }
