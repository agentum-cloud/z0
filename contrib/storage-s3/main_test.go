// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package s3storage_test

import (
	"os"
	"testing"

	"github.com/agentum-cloud/z0/pgtest"
)

// TestMain drops the databases of pgtest's pool when the tests end.
func TestMain(m *testing.M) { os.Exit(pgtest.Run(m)) }
