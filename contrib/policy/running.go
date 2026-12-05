// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"errors"
	"reflect"
	"sync"

	"github.com/agentum-cloud/z0"
)

// The statuses of a version: it is drafted, then active; a later activation retires it; a draft may be discarded.
const (
	StatusDraft     = "draft"
	StatusActive    = "active"
	StatusRetired   = "retired"
	StatusDiscarded = "discarded"
)

// The catalogue a table is checked against is the one of the app that runs, and a Hook or a Rule gets no handle to the app, so the module
// holds one per process and [Decisions] refuses a second, different one. ponytail: one catalogue per process; a catalogue the core hands
// to a Hook or a Rule replaces it with the engine's wiring.
var (
	runningMu sync.Mutex
	running   Catalogue
)

// runningCatalogue is the catalogue of the app now running.
func runningCatalogue() Catalogue {
	runningMu.Lock()
	defer runningMu.Unlock()
	return running
}

// register makes the catalogue of all the one a decision table is checked against.
func register(all []z0.Interface, opts ...CatalogueOption) error {
	cat, err := NewCatalogue(all, opts...)
	if err != nil {
		return err
	}
	runningMu.Lock()
	defer runningMu.Unlock()
	if running != nil && !reflect.DeepEqual(running, cat) {
		return errors.New("policy: this process already runs another catalogue: a table is checked against one, so every app of a process shares the schemas of the first")
	}
	running = cat
	return nil
}

func slicesClone(s []z0.Interface) []z0.Interface { return append([]z0.Interface(nil), s...) }

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }
