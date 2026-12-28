// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package skills holds the skill for a coding agent as the command z0 writes it into an application. It is for that command, and not promised.
package skills

import _ "embed"

// BusinessApp is z0-business-app/SKILL.md.
//
//go:embed z0-business-app/SKILL.md
var BusinessApp []byte
