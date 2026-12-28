// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// A tablesOption is an option of [decisions], as contrib/policy's CatalogueOption was.
type tablesOption func(*[][]byte)

func withSeed(data []byte) tablesOption { return func(o *[][]byte) { *o = [][]byte{data} } }

// decisions is what an app does: the schemas and the approval of a version (an app's own), with a test fixture. The decision tables are on in every app;
// the owners come from Z0_OWNER (TestMain gives worldOwner; assembleOwned in harness.go sets another set while z0.New reads it).
func decisions(app []z0.Interface, opts ...tablesOption) ([]z0.Interface, []z0.Option, error) {
	var seeds [][]byte
	for _, f := range opts {
		f(&seeds)
	}
	var out []z0.Option
	for _, d := range seeds {
		out = append(out, platformtest.Fixture(d))
	}
	return app, out, nil
}
