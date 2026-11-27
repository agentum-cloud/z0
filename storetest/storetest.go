// Package storetest holds the tests every z0.Store must pass. Run tests the
// storage a Store provides, through z0.Tx; RunAPI tests the API on top of it, over
// HTTP, so the rules written once in z0 (versions, If-Match, soft delete, unique
// fields) are tried on every Store too. The suite itself is internal/storetest.
package storetest

import (
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/storetest"
)

// Resources returns the resources the suites declare, for a Store that needs its tables made first.
func Resources() []z0.Resource { return storetest.Resources() }

// Run tests the storage of a Store; mk makes one with the tables of rs.
func Run(t *testing.T, mk func(t *testing.T, rs []z0.Resource) z0.Store) { storetest.Run(t, mk) }

// RunAPI tests the API over a Store that mk returns.
func RunAPI(t *testing.T, mk func(t *testing.T, rs []z0.Resource) z0.Store) {
	storetest.RunAPI(t, mk)
}
