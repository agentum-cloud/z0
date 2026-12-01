// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// Plain has moves, a delete and a policy, and nothing high impact.
type Plain struct{ Schema }

func (Plain) Fields() []Field {
	return []Field{Enum("status").Values("new", "paid", "shipped").Default("new"), String("note").MaxLen(50).Optional()}
}

func (Plain) Moves() []Move {
	return []Move{MoveTo("pay", "status", "paid").From("new"), MoveTo("ship", "status", "shipped").From("paid")}
}

func (Plain) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}

var goldenTime = regexp.MustCompile(`\d{4}-\d\d-\d\dT[0-9:.]+Z`)

// TestTheDocumentsOfAnAppWithNoHighImpactRowAreTheBytesOfBefore compares the record, the collection, the entry and the OpenAPI
// document of an app with no high-impact operation, byte for byte, with files written by the version that had no such member
// (times replaced; -update rewrites them: do it only to review a change of the document grammar).
func TestTheDocumentsOfAnAppWithNoHighImpactRowAreTheBytesOfBefore(t *testing.T) {
	const id = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	onBothStores(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Plain{}})
		if code, _, b := hdo(t, "POST", ts.URL+"/plains", `{"id":"`+id+`","note":"a"}`); code != 201 {
			t.Fatalf("create: %d %s", code, b)
		}
		for name, url := range map[string]string{"record": "/plains/" + id, "collection": "/plains", "entry": "/", "openapi": "/openapi.json"} {
			_, _, got := hdo(t, "GET", ts.URL+url, "", "Accept", "application/vnd.z0+json")
			got = goldenTime.ReplaceAllString(got, "TIME")
			file := filepath.Join("testdata", "no_high_impact_"+name+".json")
			if *update {
				if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if string(want) != got {
				t.Errorf("GET %s differs from %s:\n%s", url, file, got)
			}
		}
	})
}
