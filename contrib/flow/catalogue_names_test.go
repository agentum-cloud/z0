// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// Three names a regex and z0's own rule (ent's) spell differently: s3bucket, http_log, api_key.
type S3Bucket struct{ z0.Schema }

func (S3Bucket) Fields() []z0.Field { return []z0.Field{z0.String("label")} }

type HTTPLog struct{ z0.Schema }

func (HTTPLog) Fields() []z0.Field { return []z0.Field{z0.String("label")} }

type APIKey struct{ z0.Schema }

func (APIKey) Fields() []z0.Field { return []z0.Field{z0.String("label")} }

// The catalogue names a resource as z0 does (z0.ResourceName): the fields a condition may name are found under the name of its operations.
func TestCatalogueNamesResourcesAsCoreDoes(t *testing.T) {
	c, err := newCatalogue([]z0.Interface{S3Bucket{}, HTTPLog{}, APIKey{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"s3bucket", "http_log", "api_key"} {
		if _, ok := c.ops[n+".create"]; !ok {
			t.Fatalf("no operation of %q", n)
		}
		if len(c.fields[n]) == 0 {
			t.Fatalf("no fields under %q: %v", n, c.fields)
		}
	}
}

// FLOWRun is core's flow_run, the module's FlowRun: the clash check of Schemas compares core names, not the spellings of a regex.
type FLOWRun struct{ z0.Schema }

func (FLOWRun) Fields() []z0.Field { return []z0.Field{z0.String("label")} }

func TestSchemasRefusesAClashOfCoreNames(t *testing.T) {
	_, err := Schemas([]z0.Interface{FLOWRun{}})
	if err == nil || !strings.Contains(err.Error(), "flow_run") || !strings.Contains(err.Error(), "clash") {
		t.Fatalf("want a clash on flow_run, got %v", err)
	}
}
