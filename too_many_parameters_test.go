// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Wide's rule scopes every read to 327 ids of 200 values: the most a scope may be, 65,400 parameters.
type Wide struct{ Schema }

func (Wide) Fields() []Field { return []Field{String("note").MaxLen(20).Optional()} }

func (Wide) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) {
		fs := make([]Filter, 327)
		for n := range fs {
			vs := make([]any, 200)
			for i := range vs {
				vs[i] = fmt.Sprintf("00000000-0000-4000-8000-%012d", n*200+i)
			}
			fs[n] = In("id", vs...)
		}
		return Allow(fs...), nil
	}
}

// A scope at its bound and a filter of 200 ids more bind over 65,535 parameters: the answer is 422 too_many_parameters with the count,
// never a 500 for PostgreSQL's protocol error; the scope alone is a 200.
func TestAScopeAndAFilterOverTheParametersOfAStatementAnswer422(t *testing.T) {
	_, ts := postgresApp(t, []Interface{Wide{}})
	if code, _, b := hdo(t, "GET", ts.URL+"/wides", ""); code != 200 {
		t.Fatalf("the scope alone: %d %s", code, b)
	}
	ids := make([]string, 200)
	for i := range ids {
		ids[i] = fmt.Sprintf("00000000-0000-4000-8000-%012d", 70000+i)
	}
	code, _, b := hdo(t, "GET", ts.URL+"/wides?id_in="+strings.Join(ids, ","), "")
	if code != 422 || !strings.Contains(b, `"too_many_parameters"`) || !strings.Contains(b, "65601") {
		t.Errorf("a scope and a filter: %d %s, want 422 too_many_parameters naming 65601", code, b)
	}
}
