// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"bytes"
	_ "embed"
	"encoding/json"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

//go:embed table.schema.json
var tableBase []byte

var tableSchema = func() []byte {
	kinds, _ := json.Marshal(model.DecisionParams())
	raw := bytes.Replace(tableBase, []byte(`"enum": []`), append([]byte(`"enum": `), kinds...), 1)
	return condition.WithCalls(raw, "z0_input_value", "anyOf")
}()

// TableGrammar is the JSON Schema of the table of a decision version, written by hand beside CheckDecisionTable (the shape only: the save
// judges the meaning), with the grammar of a condition it refers to. The tests hold it to the tables of the app and of the docs.
var TableGrammar = model.NewGrammar("z0_decision_table", tableSchema, condition.Schema)
