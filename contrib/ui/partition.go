// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

// Global makes the themes Global: one look for the whole app (a theme for each partition is a later story).
func (UITheme) Global() bool { return true }

// Global makes the pointer to the theme in force Global, as the themes it names.
func (UIAppearance) Global() bool { return true }
