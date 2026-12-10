// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	_ "embed"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

//go:embed definition.schema.json
var definitionSchema []byte

// DefinitionGrammar is the JSON Schema of the definition of a flow, written by hand beside the save check (the shape only: the save judges
// the meaning), with the grammar of a condition it refers to. The tests hold it to the documents the check reads.
var DefinitionGrammar = model.NewGrammar("z0_flow_definition", definitionSchema, condition.Schema)
