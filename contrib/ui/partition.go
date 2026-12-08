// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import "github.com/agentum-cloud/z0"

// Partition makes the themes Global: one look for the whole app (a theme for each partition is a later story).
func (UITheme) Partition() z0.Partition { return z0.Global() }

// Partition makes the pointer to the theme in force Global, as the themes it names.
func (UIAppearance) Partition() z0.Partition { return z0.Global() }
