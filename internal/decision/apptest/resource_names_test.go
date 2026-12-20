// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"testing"

	"github.com/agentum-cloud/z0"
)

// Three names a regex and z0's own rule (ent's) spell differently: s3bucket, http_log, api_key.
type S3Bucket struct{ z0.Schema }

func (S3Bucket) Fields() []z0.Field { return []z0.Field{z0.String("label")} }

type HTTPLog struct{ z0.Schema }

func (HTTPLog) Fields() []z0.Field { return []z0.Field{z0.String("label")} }

type APIKey struct{ z0.Schema }

func (APIKey) Fields() []z0.Field {
	return []z0.Field{z0.String("label"), z0.Enum("status").Values("active", "revoked").Default("active")}
}
func (APIKey) Actions() []z0.Action {
	return []z0.Action{z0.Act("revoke").Sets("status", "revoked").From("active")}
}

// The catalogue names a resource as z0 does (z0.ResourceName), so an app of such types starts under Decisions and a row on each works.
func TestDocumentCatalogueNamesResourcesAsCoreDoes(t *testing.T) {
	t.Parallel()
	a := newDecisions(t, S3Bucket{}, HTTPLog{}, APIKey{})
	for _, p := range []string{"/s3buckets", "/http_logs", "/api_keys"} {
		a.want(201, "POST", p, `{"label":"x"}`, `"label"`)
		a.want(200, "GET", p, "")
	}
	cat, err := appOf([]z0.Interface{S3Bucket{}, HTTPLog{}, APIKey{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"s3bucket", "http_log", "api_key"} {
		if _, ok := cat.Resources[n]; !ok {
			t.Fatalf("no resource %q in %v", n, cat)
		}
	}
}

// The judge finds the moves of a resource under the name a request carries (core's), not under one of its own.
func TestDocumentJudgeKeepsMovesUnderCoreName(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{APIKey{}})
	if err != nil {
		t.Fatal(err)
	}
	if got := cat.Resources["api_key"].Actions; len(got) != 1 {
		t.Fatalf("moves of api_key: %v", got)
	}
}
