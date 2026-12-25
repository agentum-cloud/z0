// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"slices"

	"ariga.io/atlas/sql/schema"
	"github.com/agentum-cloud/z0/internal/model"
)

// generatedColumns lists, by table, the columns of the Generated fields of rs: the database provides their value, so a default and a
// PostgreSQL generated expression that a hand-written file gave them are the author's, and z0 declares neither.
func generatedColumns(rs []model.Resource) map[string][]string {
	out := map[string][]string{}
	for _, r := range rs {
		for _, f := range r.Fields {
			if f.Generated {
				out[r.Plural] = append(out[r.Plural], f.Name)
			}
		}
	}
	return out
}

// matchGenerated gives each Generated column of want the default and the generated expression it has in have (what the database holds),
// so that a diff and a check see no change in them and write no DROP DEFAULT or DROP EXPRESSION.
func matchGenerated(have, want *schema.Schema, gen map[string][]string) {
	for table, names := range gen {
		ht, okh := have.Table(table)
		wt, okw := want.Table(table)
		if !okh || !okw {
			continue
		}
		for _, name := range names {
			hc, okh := ht.Column(name)
			wc, okw := wt.Column(name)
			if !okh || !okw {
				continue
			}
			wc.Default = hc.Default
			wc.Attrs = slices.DeleteFunc(wc.Attrs, func(a schema.Attr) bool { _, is := a.(*schema.GeneratedExpr); return is })
			for _, a := range hc.Attrs {
				if g, is := a.(*schema.GeneratedExpr); is {
					wc.Attrs = append(wc.Attrs, g)
				}
			}
		}
	}
}
