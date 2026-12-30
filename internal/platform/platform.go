// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package platform is how a module of z0's own tree gives its first tables and flows (z0.Plugin.Rules). A package outside github.com/agentum-cloud/z0 cannot
// import it, so a module of anybody else has no such way and starts closed. That keeps an honest API narrow and isolates nothing: code of the same process
// that takes the path of a module of z0 goes round it (docs/threat-model.md).
package platform

import (
	"slices"
	"testing"
)

// Rules are the first tables of a module's own resources, and flows that reach these alone. The zero value is that of every module that is none of z0's.
type Rules struct {
	given, fixture bool
	doc            string
	grow           []string
}

// Of is the rules of doc, a JSON array in the form of internal/decision/seeds/decisions.json; an empty one says only that the module is of z0. grow names the
// resources whose type an application may embed to add to it; every other type is the module's as it is.
func Of(doc []byte, grow ...string) Rules {
	return Rules{given: true, doc: string(doc), grow: slices.Clone(grow)}
}

// Given says a module of z0 gave r.
func (r Rules) Given() bool { return r.given }

// Doc is the document.
func (r Rules) Doc() []byte { return []byte(r.doc) }

// Grows says an application may embed the type of resource.
func (r Rules) Grows(resource string) bool { return !r.given || slices.Contains(r.grow, resource) }

// Fixture is a test's own tables. A program that runs outside a test cannot give any.
func Fixture(doc []byte) Rules {
	if !testing.Testing() {
		panic("platform.Fixture is for tests alone")
	}
	return Rules{fixture: true, doc: string(doc)}
}

// IsFixture distinguishes test data from the tables of a module.
func (r Rules) IsFixture() bool { return r.fixture }

// ScopeDefinition carries the original schema names to Identity before any viewer-specific rendering.
type ScopeDefinition struct {
	Resource, Plural, Operation, Description string
}

// ScopeDefinitions reads the definitions assembled by z0 at bind time.
var ScopeDefinitions func(host any) map[string]ScopeDefinition
