// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command z0vet is the vet tool of this repository: analyzers for the rules that a test or a review used to keep. bin/check builds it and
// runs it as go vet -vettool=z0vet ./... in every module: -layers -txonly -panicvalue -shape -parshared -testhygiene -wrote -clock -claims
// fail the gate. A flag of an analyzer's name runs it alone.
package main

import (
	"github.com/agentum-cloud/z0/internal/z0vet/claims"
	"github.com/agentum-cloud/z0/internal/z0vet/clock"
	"github.com/agentum-cloud/z0/internal/z0vet/layers"
	"github.com/agentum-cloud/z0/internal/z0vet/panicvalue"
	"github.com/agentum-cloud/z0/internal/z0vet/parshared"
	"github.com/agentum-cloud/z0/internal/z0vet/shape"
	"github.com/agentum-cloud/z0/internal/z0vet/testhygiene"
	"github.com/agentum-cloud/z0/internal/z0vet/txonly"
	"github.com/agentum-cloud/z0/internal/z0vet/wrote"
	"golang.org/x/tools/go/analysis/unitchecker"
)

func main() {
	unitchecker.Main(layers.Analyzer, txonly.Analyzer, panicvalue.Analyzer, shape.Analyzer, parshared.Analyzer, testhygiene.Analyzer, wrote.Analyzer,
		clock.Analyzer, claims.Analyzer)
}
