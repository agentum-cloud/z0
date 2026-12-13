// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// maxSettingKeys bounds the settings an app declares when it stores them in a resource: the poll reloads the whole table every
// second, so the table of overrides stays small (a qualified row is one more row, not one more declaration).
const maxSettingKeys = 1000

// settingsPoll is how often a live setting is reread from the resource.
// ponytail: a poll of the whole table, no LISTEN/NOTIFY; add it when a second is too slow. Every instance reloads every active row
// (a qualified row too) each second, with no cap on the rows: a cap, or a reload of what changed since the last poll, when a table grows.
// A test can change it, so it is atomic (the poller of an app another test started goes on reading it).
var settingsPoll = tunable{def: time.Second}

// settingsPage is the rows read at a time from the resource.
const settingsPage = 200

// plugSettingsResource: see Plugin.SettingsResource.
func plugSettingsResource(name string) Option { return func(c *config) { c.settingsRes = name } }

// settingsResource is the resource named by [WithPlugin], false when the option is not given or names none.
func (c config) settingsResource(rs []model.Resource) (model.Resource, bool) {
	i := slices.IndexFunc(rs, func(r model.Resource) bool {
		return c.settingsRes != "" && (r.Name == c.settingsRes || r.Plural == c.settingsRes)
	})
	if i < 0 {
		return model.Resource{}, false
	}
	return rs[i], true
}

// hiddenValue names the members of a body that no answer of an approval_request may hold (approval.Hidden): the value of a write of the
// resource of the overrides whose key is Redacted or no longer declared (fail closed, as the reveal row reads it). It is nil when the app
// stores no overrides in a resource.
func (c config) hiddenValue(rs []model.Resource) func(context.Context, model.Resource, model.Record, model.Record) []string {
	s, ok := c.settingsResource(rs)
	if !ok {
		return nil
	}
	return func(ctx context.Context, r model.Resource, target, body model.Record) []string {
		if r.Name != s.Name {
			return nil
		}
		key, _ := body["key"].(string) // a create names its key; every other write acts on the stored row, whose key is never changed
		if target != nil {
			key, _ = target["key"].(string)
		}
		if info, known := LookupSetting(ctx, key); info.Redacted || !known {
			return []string{"value"}
		}
		return nil
	}
}

// settingsResFault is why the resource of the overrides is refused, nil when it is fine or the option is not given.
func (c config) settingsResFault(rs []model.Resource) error {
	if c.settingsRes == "" {
		return nil
	}
	r, ok := c.settingsResource(rs)
	if !ok {
		return fmt.Errorf("WithSettingsResource: the app has no resource %q", c.settingsRes)
	}
	var errs []error
	for _, w := range []struct {
		name   string
		unique bool
		enum   bool
	}{{"key", true, false}, {"value", false, false}, {"status", false, true}} {
		f, ok := r.Field(w.name)
		switch {
		case !ok || f.Type != model.String:
			errs = append(errs, fmt.Errorf("WithSettingsResource: %q needs a String field %q", c.settingsRes, w.name))
		case w.unique && !f.Unique:
			errs = append(errs, fmt.Errorf("WithSettingsResource: the field %q of %q must be Unique", w.name, c.settingsRes))
		case w.enum && !slices.Contains(f.Enum, "active"):
			errs = append(errs, fmt.Errorf("WithSettingsResource: the field %q of %q must be an Enum with the value active", w.name, c.settingsRes))
		}
	}
	if len(c.settings) > maxSettingKeys {
		errs = append(errs, fmt.Errorf("WithSettingsResource: %d settings are declared, at most %d: the table is reloaded every second", len(c.settings), maxSettingKeys))
	}
	return errors.Join(errs...)
}

// stampRedacted sets, when the resource of the overrides has a Bool field redacted (contrib/settings), each row's redacted to whether its
// key is Redacted or not declared now (fail closed), in one write as the system (engine.StampRedacted): a reveal row reads it.
func stampRedacted(ctx context.Context, c config, st model.Store, rs []model.Resource, snap *settingSnap) error {
	r, ok := c.settingsResource(rs)
	if f, has := r.Field("redacted"); !ok || !has || f.Type != model.Bool {
		return nil
	}
	sctx := withSettings(model.WithRequestID(model.WithAt(ctx), model.NewID()), snap)
	redacted := func(key string) bool { info, ok := LookupSetting(sctx, key); return !ok || info.Redacted }
	return st.Do(sctx, func(tx model.Tx) error {
		return engine.StampRedacted(sctx, tx, r, redacted, model.Stamp{At: model.AtFrom(sctx)})
	})
}

// hideStale is rs with the resource of the overrides, when it has a Bool redacted (contrib/settings), showing no value
// on a row stamped open whose key this release declares Redacted, to every caller, on top of the mask of the rule's decision. The stamp is
// what a reveal row reads; in a rolling deploy an older release may write a row stamped open after this one stamped them all at New, and
// this release's declaration can only hide more.
func (c config) hideStale(rs []model.Resource) []model.Resource {
	r, ok := c.settingsResource(rs)
	if f, has := r.Field("redacted"); !ok || !has || f.Type != model.Bool || r.Policy == nil {
		return rs
	}
	out := slices.Clone(rs)
	i := slices.IndexFunc(out, func(x model.Resource) bool { return x.Name == r.Name })
	if _, has := r.Field("value"); has { // a row stamped redacted keeps no value in the trail: the mask below is the reader's, the writer the rows spare sees it
		out[i].Redacts = func(rec model.Record) []string {
			if v, _ := rec["redacted"].(bool); v {
				return []string{"value"}
			}
			return nil
		}
	}
	var keys []any
	for _, s := range c.settings {
		if d := s.decl(); d.redacted {
			keys = append(keys, d.key)
		}
	}
	if len(keys) == 0 {
		return out
	}
	// ponytail: a resource without base is matched on key alone, so its qualified rows ("k@q") are not hidden here; contrib/settings has base
	by := "key"
	if _, has := r.Field("base"); has {
		by = "base"
	}
	var open []model.Cond // the key is none of the Redacted ones (a NULL key is not open: hidden)
	for chunk := range slices.Chunk(keys, model.MaxLimit) {
		open = append(open, model.CondNotIn(by, chunk...))
	}
	shown := model.CondAny(model.CondEq("redacted", true), model.CondAll(open...))
	var fields []string
	if _, has := r.Field("value"); has {
		fields = append(fields, "value")
	}
	rule := r.Policy
	out[i].Policy = func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		d, err := rule(ctx, rd, req)
		if err != nil || !d.Allowed {
			return d, err
		}
		m := maps.Clone(d.Mask)
		if m == nil {
			m = map[string]model.Cond{}
		}
		for _, f := range fields {
			if had, has := m[f]; has {
				m[f] = model.CondAll(had, shown)
			} else {
				m[f] = shown
			}
		}
		d.Mask = m
		return d, nil
	}
	return out
}

// resSource reads the overrides from the resource of the store, as the system: no rule, live rows with status active.
type resSource struct {
	s model.Store
	r string // the resource name
}

func (o resSource) load(ctx context.Context) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	err := o.s.View(ctx, func(tx model.Tx) error {
		clear(out) // View may run fn again
		q := model.Query{
			Filters:   []model.Where{{Field: "status", Type: model.String, Cmp: model.Eq, Value: "active"}},
			SortField: "created_at", SortType: model.Time, Limit: settingsPage,
		}
		for {
			rows, err := tx.List(o.r, q)
			if err != nil {
				return err
			}
			for _, rec := range rows {
				k, _ := rec["key"].(string)
				v, _ := rec["value"].(string)
				out[k] = json.RawMessage(v)
			}
			if len(rows) < settingsPage {
				return nil
			}
			last := rows[len(rows)-1]
			q.After = &model.Position{Value: last["created_at"], ID: fmt.Sprint(last["id"])}
		}
	})
	return out, err
}

// one is the stored value of key (nil when none is active): the one row of the key, not the table.
func (o resSource) one(ctx context.Context, key string) (raw json.RawMessage, err error) {
	err = o.s.View(ctx, func(tx model.Tx) error {
		raw = nil // View may run fn again
		rows, err := tx.List(o.r, model.Query{Filters: []model.Where{
			{Field: "key", Type: model.String, Cmp: model.Eq, Value: key},
			{Field: "status", Type: model.String, Cmp: model.Eq, Value: "active"},
		}, SortField: "created_at", SortType: model.Time, Limit: 1})
		if err == nil && len(rows) == 1 {
			v, _ := rows[0]["value"].(string)
			raw = json.RawMessage(v)
		}
		return err
	})
	return raw, err
}

// pollSettings reloads the overrides every settingsPoll and swaps the snapshot, until the returned stop is called. A failed read keeps
// the values in force.
func pollSettings(src settingSource, snap *settingSnap) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(settingsPoll.Get())
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				m, err := src.load(ctx)
				if err != nil {
					if ctx.Err() == nil {
						slog.Warn("z0: the settings could not be reloaded: the values in force stay", "err", err)
					}
					continue
				}
				snap.swap(withSettings(ctx, snap), m)
			}
		}
	}()
	return func() { cancel(); <-done }
}
