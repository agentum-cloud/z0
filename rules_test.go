// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

// Alpha is a resource whose table allows every request (rowsOf, s32_r2_helpers_test.go).
type Alpha struct{ Schema }

func (Alpha) Plural() string  { return "alphas" }
func (Alpha) Fields() []Field { return []Field{String("n").MaxLen(5).Optional()} }
