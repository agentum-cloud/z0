// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// scratchWithDDL is a scratch database that holds the app's own DDL: its resources and core's tables (the outbox and the owner
// declarations are always there, so migrate.DDL of the resources alone is not enough).
func scratchWithDDL(t *testing.T, schemas []Interface) string {
	t.Helper()
	url := scratch(t)
	code, ddl, errs := do(t, envOf(), schemas, "ddl")
	if code != 0 {
		t.Fatalf("ddl: %d %s", code, errs)
	}
	exec(t, url, ddl)
	return url
}

// The timeout of a list is a setting of core, listed with the app's own, Live, bounded, and what the PostgreSQL store reads in every read.
func TestTheListTimeoutIsALiveSettingOfCore(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Tuned{}}, plugSettings(sMax))
	_, b := send(t, "GET", ts.URL+"/openapi.json", "", "")
	var doc struct {
		S map[string]struct {
			Default int                            `json:"default"`
			Schema  struct{ Minimum, Maximum int } `json:"schema"`
			Live    bool                           `json:"live"`
		} `json:"x-z0-settings"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil {
		t.Fatal(err)
	}
	d, ok := doc.S["z0.store.list_timeout"]
	if !ok || d.Default != 5000 || d.Schema.Minimum != 100 || d.Schema.Maximum != 60000 || !d.Live {
		t.Errorf("z0.store.list_timeout: %v %+v", ok, d)
	}
}

func TestThePostgreSQLStoreReadsTheListTimeoutOfTheRequest(t *testing.T) {
	t.Parallel()
	url := scratchWithDDL(t, []Interface{Tuned{}})
	a, err := newEnv(envOf("DATABASE_URL", url), []Interface{Tuned{}}, plugSettings(sMax), withSource(map[string]string{"z0.store.list_timeout": "250"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	s, ok := a.store.(*postgres.Store)
	if !ok || s.ListTimeout == nil {
		t.Fatalf("the store %T has no hook for the list timeout", a.store)
	}
	if got := s.ListTimeout(a.carry(t.Context())); got != 250*time.Millisecond {
		t.Errorf("the timeout of a request is %v, want the stored 250ms", got)
	}
	if s.PathDepth == nil {
		t.Errorf("the store %T has no hook for the path depth", a.store)
	}
	if got := s.ListTimeout(t.Context()); got != postgres.DefaultListTimeout {
		t.Errorf("with no settings in the context %v, want the default", got)
	}
}

// An app that registers no setting has no snapshot to read, and every read of its PostgreSQL store still has the timeout of 5 s.
func TestAnAppWithNoSettingsReadsWithTheDefaultTimeout(t *testing.T) {
	t.Parallel()
	url := scratchWithDDL(t, []Interface{Tuned{}})
	a, err := newEnv(envOf("DATABASE_URL", url), []Interface{Tuned{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	s, ok := a.store.(*postgres.Store)
	if !ok {
		t.Fatalf("the store is %T", a.store)
	}
	if got := s.ListTimeout(a.carry(t.Context())); got != 5*time.Second {
		t.Errorf("a read of an app with no settings has the timeout %v, want 5s", got)
	}
}

// K of a path is a setting of core: not Live, high impact, bounded, and what PostgreSQL reads in every walk.
func TestThePathDepthIsASettingOfCore(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Tuned{}}, plugSettings(sMax))
	_, b := send(t, "GET", ts.URL+"/openapi.json", "", "")
	var doc struct {
		S map[string]struct {
			Default    int                            `json:"default"`
			Schema     struct{ Minimum, Maximum int } `json:"schema"`
			Live       bool                           `json:"live"`
			HighImpact bool                           `json:"high_impact"`
		} `json:"x-z0-settings"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil {
		t.Fatal(err)
	}
	d, ok := doc.S["z0.policy.path_depth"]
	if !ok || d.Default != 64 || d.Schema.Minimum != 1 || d.Schema.Maximum != 1024 || d.Live {
		t.Errorf("z0.policy.path_depth: %v %+v", ok, d)
	}
}

func TestTheStoresReadThePathDepthOfTheRequest(t *testing.T) {
	t.Parallel()
	a, err := newEnv(pgEnv(t, []Interface{Tuned{}}), []Interface{Tuned{}}, append(allowAllSeed([]Interface{Tuned{}}), plugSettings(sMax), withSource(map[string]string{"z0.policy.path_depth": "3"}))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if got := pathDepth.Get(a.carry(t.Context())); got != 3 {
		t.Errorf("K of a request is %d, want the stored 3", got)
	}
	if got := pathDepth.Get(t.Context()); got != model.DefaultPathDepth {
		t.Errorf("with no settings in the context K is %d, want the default", got)
	}
}

// The most items of an each step is a setting of core (18.57): Live, 1 to a fixed ceiling of 10000, read from the source of the request; a value
// over the ceiling is ignored (the default is answered), so no source admits a snapshot that is larger.
func TestEachMaxIsASettingOfCore(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Tuned{}}, plugSettings(sMax))
	_, b := send(t, "GET", ts.URL+"/openapi.json", "", "")
	var doc struct {
		S map[string]struct {
			Default int                            `json:"default"`
			Schema  struct{ Minimum, Maximum int } `json:"schema"`
			Live    bool                           `json:"live"`
		} `json:"x-z0-settings"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil {
		t.Fatal(err)
	}
	if d, ok := doc.S["z0.flow.each_max"]; !ok || d.Default != 1000 || d.Schema.Minimum != 1 || d.Schema.Maximum != 10000 || !d.Live {
		t.Errorf("z0.flow.each_max: %v %+v", ok, d)
	}
	seed := func(v string) []Option {
		return append(allowAllSeed([]Interface{Tuned{}}), plugSettings(sMax), withSource(map[string]string{"z0.flow.each_max": v}))
	}
	a, err := newEnv(pgEnv(t, []Interface{Tuned{}}), []Interface{Tuned{}}, seed("3")...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if got := flowEachMax.Get(a.carry(t.Context())); got != 3 {
		t.Errorf("the most items of a request is %d, want the stored 3", got)
	}
	if got := flowEachMax.Get(t.Context()); got != 1000 {
		t.Errorf("with no settings in the context it is %d, want the default 1000", got)
	}
	if got := flowEachMax.Get(snapOf(t, map[string]string{"z0.flow.each_max": "10001"}, flowEachMax)); got != 1000 {
		t.Errorf("a stored value of 10001, over the ceiling, is answered %d, want the default 1000", got)
	}
}

// Core registers its settings whether or not the app registers its own: an app with none still reads K from its source.
func TestTheSettingsOfCoreNeedNoSettingOfTheApp(t *testing.T) {
	t.Parallel()
	a, err := newEnv(pgEnv(t, []Interface{Tuned{}}), []Interface{Tuned{}}, append(allowAllSeed([]Interface{Tuned{}}), withSource(map[string]string{"z0.policy.path_depth": "3"}))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if got := pathDepth.Get(a.carry(t.Context())); got != 3 {
		t.Errorf("K of a request of an app with no setting of its own is %d, want the stored 3", got)
	}
}
