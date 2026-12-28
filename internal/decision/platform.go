// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"fmt"
	"slices"
)

// ModuleTables names the module that supplies each first table. CheckSeeds
// refuses malformed documents before the application can serve them.
func ModuleTables(docs []SeedDoc) map[string]string {
	out := map[string]string{}
	for _, doc := range docs {
		if !doc.OfZ0 {
			continue
		}
		entries, _ := parseSeed(doc.JSON)
		for _, entry := range entries {
			if entry.isTable() {
				out[entry.Resource] = doc.Module
			}
		}
	}
	return out
}

// CheckRules bounds a module's first tables and flows to the resources it declares.
// CheckSeeds checks the shape and uniqueness of the entries across modules.
func CheckRules(module string, doc []byte, own []string, names func(any) ([]string, error)) error {
	if len(doc) == 0 {
		return nil
	}
	entries, err := parseSeed(doc)
	if err != nil {
		return fmt.Errorf("plugin %q Rules: %w", module, err)
	}
	for _, entry := range entries {
		resources := []string{entry.Resource}
		if entry.Definition != nil {
			var def any
			if err = json.Unmarshal(entry.Definition, &def); err == nil {
				resources, err = names(def)
			}
			if err != nil {
				return fmt.Errorf("plugin %q Rules: flow %q: %w", module, entry.Name, err)
			}
		}
		for _, name := range resources {
			if !slices.Contains(own, name) {
				return fmt.Errorf("plugin %q Rules: %q names %q, which is not in its Schemas", module, entry.Name, name)
			}
		}
	}
	return nil
}
