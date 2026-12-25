// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "maps"

// Hide is rec without the Secret fields of r and without its set of writers: what every answer is made from. It returns rec itself
// when r has none to cut, else a copy (a stored record is never changed in place).
// Law: Secret.outputs_independent_of_secrets
func Hide(r Resource, rec Record) Record {
	var out Record
	for _, f := range r.Fields {
		if _, has := rec[f.Name]; f.Secret && has {
			if out == nil {
				out = maps.Clone(rec)
			}
			delete(out, f.Name)
		}
	}
	if _, has := rec[WritersField]; has {
		if out == nil {
			out = maps.Clone(rec)
		}
		delete(out, WritersField)
	}
	if out == nil {
		return rec
	}
	return out
}

// HideAll is Hide of each record of recs, in place in the slice.
func HideAll(r Resource, recs []Record) {
	for i, rec := range recs {
		recs[i] = Hide(r, rec)
	}
}
