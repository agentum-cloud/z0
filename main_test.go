// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"os"
	"testing"

	"github.com/agentum-cloud/z0/pgtest"
)

// TestMain drops the databases of pgtest's pool when the tests end.
func TestMain(m *testing.M) { os.Exit(pgtest.Run(m)) }

// after is t.Cleanup for what holds much, an application, its server or its pool: it lets go of f when it has run. A test keeps the functions of its
// Cleanups, and the package keeps every parallel test, until the last one has ended: under -race the applications of all of them took 14 GB.
func after(t testing.TB, f func()) {
	t.Helper()
	t.Cleanup(func() {
		f()
		f = nil
	})
}
