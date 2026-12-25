// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package clock

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

// TestClock: an instant of Go's clock (a Request's At, z0.At, model.AtFrom, time.Now, a variable or a stamp made of one) written into a
// column that the package's SQL compares with the database's clock (a constant or a migration, either side, greatest or least) is reported:
// a map element, a map literal's member, a call that names the column and then the value; the 18.18 M1 shape is among them. A column
// compared with a $n only, the epoch, a duration, a test file and a write marked //z0vet:clock with a reason are not; a mark with no reason is.
func TestClock(t *testing.T) {
	t.Parallel()
	a := newAnalyzer()
	if err := a.Flags.Set("module", "m"); err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, analysistest.TestData(), a, "m/k")
}
