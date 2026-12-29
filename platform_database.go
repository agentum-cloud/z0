// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"fmt"
	"slices"

	"github.com/agentum-cloud/z0/internal/duties"
	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// Never promote an application's schema to installer DDL on its name alone.
// Law: Duties.installer_names
func (c config) platformDDL(rs []model.Resource, platform bool, installed ...string) (string, error) {
	for _, r := range rs {
		if !duties.Closed(r.Plural) || isCoreSchema(r.Name) {
			continue
		}
		if r.Name == "audit" && slices.ContainsFunc(c.given, func(g givenRules) bool { return g.module == "audit" && slices.Contains(g.own, r.Name) }) {
			continue
		}
		return "", fmt.Errorf("%s is reserved for the platform", r.Plural)
	}
	return migrate.SplitDDL(rs, c.extra(rs), platform, installed...)
}
