// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package flow holds a workflow as data: a flow is a name, a version is one immutable JSON definition of nodes, and the module checks every
// definition with one validator that answers every fault at its JSON pointer. A version carries, written by the server and never changed,
// who published it, what it may call (the allow-list of literal targets), whether it is high impact and the scopes of the publisher cut down
// to what the allow-list needs. Who may publish and activate is the policy engine's to say (contrib/policy judges the moves flow.publish and
// flow.activate); the module imports no policy code and has no SQL. Nothing runs here: the interpreter is a later part of the module.
package flow

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/agentum-cloud/z0"
)

// The statuses of a version.
const (
	StatusDraft     = "draft"
	StatusPublished = "published"
	StatusActive    = "active"
	StatusRetired   = "retired"
	StatusDiscarded = "discarded"
)

// authorityTTL is how long the authority a publisher gave a version lasts; a run is refused after it (renew, or adopt by another person).
var authorityTTL = &z0.Setting[time.Duration]{Key: "flow.authority.ttl", Default: 90 * 24 * time.Hour, Min: time.Hour, Max: 365 * 24 * time.Hour, Doc: "How long the authority a publisher gave a flow version lasts."}

// Options is what an app gives z0.Run next to the schemas of Schemas: the setting of the module.
func Options() []z0.Option { return []z0.Option{z0.WithSettings(authorityTTL)} }

// Option changes what Schemas holds.
type Option func(*config)

type config struct{ ttl time.Duration }

// WithAuthorityTTL is the authority a publisher gives when the setting flow.authority.ttl has no override (default 90 days).
func WithAuthorityTTL(d time.Duration) Option { return func(c *config) { c.ttl = d } }

// held is the catalogue of the app and the module's options, as a definition is checked against it when a version is saved. A Hook is built from the type,
// not from a value an app holds, so the module holds one per process and Schemas refuses a second, different one.
// ponytail: one catalogue per process, as contrib/policy; a catalogue core hands to a Hook replaces it.
var (
	mu   sync.Mutex
	cat  *catalogue
	conf config
)

func current() (*catalogue, config) {
	mu.Lock()
	defer mu.Unlock()
	return cat, conf
}

// Schemas is the list of the app with the resources of the module added, and makes the catalogue of that whole list the one a definition is
// checked against: `schemas, err := flow.Schemas(schema.All)`, then `z0.Run(schemas, flow.Options()...)`. An app schema of one of the module's
// names (flow, flow_version, flow_run, flow_step, flow_connection, flow_task, flow_trigger) is refused here, naming it.
func Schemas(app []z0.Interface, opts ...Option) ([]z0.Interface, error) {
	mine := []z0.Interface{Flow{}, FlowVersion{}, FlowRun{}, FlowStep{}, FlowConnection{}, FlowTask{}, FlowTrigger{}}
	for _, a := range app {
		for _, m := range mine {
			if n := z0.ResourceName(a); n == z0.ResourceName(m) {
				return nil, fmt.Errorf("flow: the app has a schema named %s: the module's resource of that name would clash with it; rename yours", n)
			}
		}
	}
	all := append(append([]z0.Interface(nil), app...), mine...)
	c, err := newCatalogue(app) // the targets of a flow are the app's controls only: a flow never calls the module's own (publish, activate, resolve ...)
	if err != nil {
		return nil, err
	}
	var o config
	for _, f := range opts {
		f(&o)
	}
	if o.ttl != 0 && (o.ttl < authorityTTL.Min || o.ttl > authorityTTL.Max) {
		return nil, fmt.Errorf("flow: WithAuthorityTTL %v is outside %v to %v, the bounds of the setting flow.authority.ttl", o.ttl, authorityTTL.Min, authorityTTL.Max)
	}
	mu.Lock()
	defer mu.Unlock()
	if cat != nil && (!reflect.DeepEqual(cat, c) || conf != o) {
		return nil, errors.New("flow: this process already runs another catalogue: a definition is checked against one, so every app of a process shares the schemas of the first")
	}
	cat, conf = c, o
	return all, nil
}
