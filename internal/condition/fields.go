// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import "github.com/agentum-cloud/z0/internal/model"

// FieldsOf lists the fields of r as a condition reads them: its vocabulary (the system columns, then the declared fields and the edges;
// a JSON field with its kind and no comparison), and last the Secrets, each marked Secret, so a condition that names one is refused as
// secret_field and not as an unknown field.
func FieldsOf(r model.Resource) []Field {
	var out []Field
	for _, v := range r.Vocabulary() {
		f, _ := r.Field(v.Name) // the zero Field for a system column, which has no scale
		out = append(out, Field{Name: v.Name, Kind: v.Kind, Enum: len(v.Enum) > 0, Values: v.Enum, Scale: f.Scale, Target: f.Target})
	}
	for _, f := range r.Fields {
		if f.Secret {
			out = append(out, Field{Name: f.Name, Kind: model.Types[f.Type].Name, Secret: true})
		}
	}
	return out
}
