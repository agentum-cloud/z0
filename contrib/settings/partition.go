// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings

// Global makes the overrides Global: a setting is the app's, not one company's, and core reads it for every request.
func (Setting) Global() bool { return true }

// Global makes the approvals Global, as the setting they approve.
func (SettingApproval) Global() bool { return true }
