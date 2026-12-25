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
//
// Its second part is the page: [New] makes the [UI] of an application from its schemas and [WithSession], and [UI.Options] gives z0 the
// page at the prefix ("/app" by default), the API for it as the person of the session, and the files of the embedded web app (React, built into
// dist/) at /app-assets/, with the licences of the code it ships at /app-assets/THIRD-PARTY-NOTICES.txt. The page carries a nonce and the config, a document the web app reads at boot.
//
// An application that wants a page of its own there builds the web app itself, with the npm package @agentum-cloud/z0-ui, and gives the build with [Bundle] and
// each page with [Page], which says by a [Need] who has it.
package ui
