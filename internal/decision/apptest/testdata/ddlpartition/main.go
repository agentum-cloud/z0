// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command ddlpartition prints the DDL of the partitioning tests' resources: go run ./testdata/ddlpartition ddl > testdata/partition.sql
package main

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision/fixture"
)

func main() {
	z0.Run(fixture.PartitionSchemas(), z0.WithDecisionTables(nil), fixture.PartitionOption())
}
