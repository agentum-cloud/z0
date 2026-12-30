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
		return fmt.Errorf("Plugin.SettingsResource: the app has no resource %q", c.settingsRes)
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
			errs = append(errs, fmt.Errorf("Plugin.SettingsResource: %q needs a String field %q", c.settingsRes, w.name))
		case w.unique && !f.Unique:
			errs = append(errs, fmt.Errorf("Plugin.SettingsResource: the field %q of %q must be Unique", w.name, c.settingsRes))
		case w.enum && !slices.Contains(f.Enum, settingStatusActive):
			errs = append(errs, fmt.Errorf("Plugin.SettingsResource: the field %q of %q must be an Enum with the value active", w.name, c.settingsRes))
		}
	}
	if len(c.settings) > maxSettingKeys {
		errs = append(errs, fmt.Errorf("Plugin.SettingsResource: %d settings are declared, at most %d: the table is reloaded every second", len(c.settings), maxSettingKeys))
	}
	return errors.Join(errs...)
}

// The two statuses of an override core reads and writes; the resource may declare others, whose rows are not in force.
const (
	// settingStatusActive is the status of an override whose value is in force.
	settingStatusActive = "active"
	// settingStatusOutOfBounds is that of one that is not in force because the declaration of its key now refuses its value, or no longer
	// declares the key: the row says so instead of listing active while Get serves the default.
	settingStatusOutOfBounds = "out_of_bounds"
)

// stampSettings sets, at the start, in one write as the system (engine.StampSettings), the members of each row of the resource of the
// overrides that follow the declarations of this release:
//   - redacted, when it has a Bool field redacted (contrib/settings): whether its key is Redacted or not declared now (fail closed), which a
//     reveal row reads;
//   - status, when its Enum has out_of_bounds: a live active row whose value the declaration of its key now refuses (settingInBounds)
//     becomes out_of_bounds, and an out_of_bounds row the bounds take again becomes active (a release that widens them revives it). A
//     deleted row keeps its status: its restore, active or out_of_bounds, is held to the bounds of the release that restores it
//     (contrib/settings' Hook), and the next start stamps it.
//
// What is in force on an instance is still its own bounds' answer (the poll reads both statuses): the stamp is what a list shows.
func stampSettings(ctx context.Context, c config, st model.Store, rs []model.Resource, snap *settingSnap) error {
	r, ok := c.settingsResource(rs)
	f, has := r.Field("redacted")
	redacted := ok && has && f.Type == model.Bool
	s, _ := r.Field("status")
	status := ok && slices.Contains(s.Enum, settingStatusOutOfBounds)
	if !redacted && !status {
		return nil
	}
	sctx := withSettings(model.WithRequestID(model.WithAt(ctx), model.NewID()), snap)
	want := func(rec model.Record) map[string]any {
		key, _ := rec["key"].(string)
		out := map[string]any{}
		if redacted {
			info, ok := LookupSetting(sctx, key)
			out["redacted"] = !ok || info.Redacted
		}
		if was, _ := rec["status"].(string); status && model.IsLive(rec) && (was == settingStatusActive || was == settingStatusOutOfBounds) { // a restore checks a deleted one
			v, _ := rec["value"].(string)
			out["status"] = settingStatusOutOfBounds
			if settingInBounds(snap, key, json.RawMessage(v)) {
				out["status"] = settingStatusActive
			}
		}
		return out
	}
	return st.Do(sctx, func(tx model.Tx) error {
		return engine.StampSettings(sctx, tx, r, want, model.Stamp{At: model.AtFrom(sctx)})
	})
}

// hideStale is rs with the resource of the overrides, when it has a Bool redacted (contrib/settings), showing no value
// on a row stamped open whose key this release declares Redacted, to every caller, on top of the mask of the rule's decision. The stamp is
// what a reveal row reads; in a rolling deploy an older release may write a row stamped open after this one stamped them all at New, and
// this release's declaration can only hide more.
func (c config) hideStale(rs []model.Resource) []model.Resource {
	r, ok := c.settingsResource(rs)
	if f, has := r.Field("redacted"); !ok || !has || f.Type != model.Bool || r.Judge == nil {
		return rs
	}
	out := slices.Clone(rs)
	i := slices.IndexFunc(out, func(x model.Resource) bool { return x.Name == r.Name })
	var keys []any
	for _, s := range c.settings {
		if d := s.decl(); d.redacted {
			keys = append(keys, d.key)
		}
	}
	// ponytail: a resource without base is matched on key alone, so its qualified rows ("k@q") are not hidden here; contrib/settings has base
	by := "key"
	if _, has := r.Field("base"); has {
		by = "base"
	}
	if _, has := r.Field("value"); has {
		// The trail keeps no value of a row stamped redacted, which the writer the rows spare sees, nor of one the mask below hides from every reader: that
		// mask is told to the write as its writer's own, who may have sent the value.
		// Law: MaskWrite.others_as_today
		out[i].Redacts = func(rec model.Record) []string {
			stamped, _ := rec["redacted"].(bool)
			if key, named := rec[by].(string); stamped || len(keys) > 0 && (!named || slices.Contains(keys, any(key))) {
				return []string{"value"}
			}
			return nil
		}
	}
	if len(keys) == 0 {
		return out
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
	rule := r.Judge
	out[i].Judge = func(ctx context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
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

// resSource reads the overrides from the resource of the store, as the system: no rule, live rows with status active or out_of_bounds.
type resSource struct {
	s model.Store
	r string // the resource name
}

// storedStatus picks the rows the instance holds to its own bounds: the active ones, and those the last release to start stamped out_of_bounds, so an
// instance of a release whose bounds still take the value keeps it in force while a rolling deploy runs (decode drops a value out of bounds).
var storedStatus = model.Where{Field: "status", Type: model.String, Cmp: model.In, Value: []any{settingStatusActive, settingStatusOutOfBounds}}

func (o resSource) load(ctx context.Context) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	err := o.s.View(ctx, func(tx model.Tx) error {
		clear(out) // View may run fn again
		q := model.Query{
			Filters:   []model.Where{storedStatus},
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
			storedStatus,
		}, SortField: "created_at", SortType: model.Time, Limit: 1})
		if err == nil && len(rows) == 1 {
			v, _ := rows[0]["value"].(string)
			raw = json.RawMessage(v)
		}
		return err
	})
	return raw, err
}

// pollSettings reloads the overrides every period (a second: tuning.settingsPoll) and swaps the snapshot, until the returned stop is called. A
// failed read keeps the values in force.
// ponytail: a poll of the whole table, no LISTEN/NOTIFY; add it when a second is too slow. Every instance reloads every active row
// (a qualified row too) each second, with no cap on the rows: a cap, or a reload of what changed since the last poll, when a table grows.
func pollSettings(src settingSource, snap *settingSnap, period time.Duration, after ...func()) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(period)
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
				} else {
					snap.swap(withSettings(ctx, snap), m)
				}
				for _, f := range after {
					f()
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}
