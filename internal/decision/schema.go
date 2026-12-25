// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	_ "embed"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

//go:embed table.schema.json
var tableSchema []byte

// TableGrammar is the JSON Schema of the table of a decision version, written by hand beside CheckDecisionTable (the shape only: the save
// judges the meaning), with the grammar of a condition it refers to. The tests hold it to the tables of the app and of the docs.
var TableGrammar = model.NewGrammar("z0_decision_table", tableSchema, condition.Schema)
