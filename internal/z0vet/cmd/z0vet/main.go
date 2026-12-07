// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command z0vet is the vet tool of this repository: analyzers for the rules that a test or a review used to keep. bin/check builds it and
// runs it as go vet -vettool=z0vet ./... in every module; each analyzer has a flag of its name (-layers, -testglobal, ...) to run it alone.
package main

import (
	"github.com/agentum-cloud/z0/internal/z0vet/layers"
	"github.com/agentum-cloud/z0/internal/z0vet/testglobal"
	"github.com/agentum-cloud/z0/internal/z0vet/txonly"
	"golang.org/x/tools/go/analysis/unitchecker"
)

func main() {
	unitchecker.Main(layers.Analyzer, testglobal.Analyzer, txonly.Analyzer)
}
