// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command ddlfixture prints the DDL of the compile tests' resource: go run ./testdata/ddlfixture ddl > testdata/fixture.sql
package main

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision/fixture"
)

// The tables are wired, as the worlds of the tests wire them: the first tables declare their owners in z0_owner.
func main() { z0.Run([]z0.Interface{fixture.Item{}}, z0.WithDecisionTables(nil)) }
