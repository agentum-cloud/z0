// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package platformtest links z0's tests to the tables of their fixtures.
package platformtest

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// Fixture supplies tables to a test without adding a handler or a schema.
func Fixture(doc []byte) z0.Option {
	_, opt := z0.WithPlugin(z0.Plugin{Rules: platform.Fixture(doc)})
	return opt
}
