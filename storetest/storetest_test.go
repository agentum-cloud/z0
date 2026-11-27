package storetest_test

import (
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/storetest"
)

// The public names forward to the suite: a memory store passes both runs, and Resources names what the suite declares.
func TestTheForwardsRunTheSuite(t *testing.T) {
	mk := func(t *testing.T, rs []z0.Resource) z0.Store { return z0.NewMemoryStore(rs...) }
	if len(storetest.Resources()) == 0 {
		t.Fatal("Resources is empty")
	}
	storetest.Run(t, mk)
	storetest.RunAPI(t, mk)
}
