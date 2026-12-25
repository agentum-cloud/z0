// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package version is the one place the version string of the program is made: OpenAPI and MCP both say it.
package version

import "runtime/debug"

// dev is the version of a program that was not built from a tagged module: go run, a test, a build without module information.
const dev = "0.0.0-dev"

// Of is the one version string of the program: the OpenAPI document's info.version and the MCP server's version.
// It is the version of the main module that bi (debug.ReadBuildInfo) gives, or "0.0.0-dev" when there is none or it is "(devel)".
func Of(bi *debug.BuildInfo, ok bool) string {
	if !ok || bi == nil || bi.Main.Version == "" || bi.Main.Version == "(devel)" {
		return dev
	}
	return bi.Main.Version
}
