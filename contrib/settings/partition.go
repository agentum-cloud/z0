// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings

import "github.com/agentum-cloud/z0"

// Partition makes the overrides Global: a setting is the app's, not one company's, and core reads it for every request.
func (Setting) Partition() z0.Partition { return z0.Global() }

// Partition makes the approvals Global, as the setting they approve.
func (SettingApproval) Partition() z0.Partition { return z0.Global() }
