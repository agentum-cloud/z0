// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package ui is the module of the z0 app interface: the screens an application serves under one prefix, built on the API every
// resource already has. Its first part is the theme, as two ordinary resources: [UITheme] (a saved theme, Immutable) and [UIAppearance]
// (the pointer to the theme in force). An application lists both in the schemas it gives z0.New (the first made with [NewTheme], which
// checks the application's own Base theme when the app is built), gives [Options] and z0.WithSeed([Seed]); a signed-in caller reads, a person or an agent that holds
// [Scope] creates and deletes a theme and writes the pointer. The Hook of the theme checks every token with the
// closed grammar of the subpackage theme and the contrast floor on the merged result, and a client never sets warnings. The module writes no
// SQL and has no writer: it declares schemas and Hooks, and core does the rest. The pointer keeps its own set_kind and set_via (core
// records the kind and the agent of a creation only, not of a later write).
package ui
