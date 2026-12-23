// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import _ "embed"

// Schema is the JSON Schema of the grammar of a condition (and of its values), written by hand beside the parser: a JSON object of the
// entries z0_condition and z0_value of components/schemas. The tests in this package hold it to the documents the parser reads.
//
//go:embed condition.schema.json
var Schema []byte
