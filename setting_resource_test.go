// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// An Ovr is the resource of the overrides, as contrib/settings declares it, with a hook that asks the registry about the key.
type Ovr struct{ Schema }

func (Ovr) Fields() []Field {
	return []Field{String("key").MaxLen(100).Unique(), String("value").MaxLen(100), Enum("status").Values("active", "off").Default("active")}
}
func (Ovr) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if _, ok := LookupSetting(ctx, rec["key"].(string)); !ok && req.Op == OpCreate {
			return errors.New("no such setting")
		}
		if req.Op == OpCreate && !slices.ContainsFunc(DeclaredSettings(ctx), func(i SettingInfo) bool { return i.Key == rec["key"] }) {
			return errors.New("the key is not among the declared settings")
		}
		return nil
	}
}

// A BadOvr lacks the Unique key and the active status.
type BadOvr struct{ Schema }

func (BadOvr) Fields() []Field {
	return []Field{String("key").MaxLen(100), String("value").MaxLen(100), Enum("status").Values("on", "off").Default("on")}
}

// pollEvery sets the settings poll of the test's apps to d. Called before the app is made, its restore is a Cleanup that runs after the app's
// Cleanup has closed the app and so stopped the poller that reads it (a deferred restore would run while it still runs).
func pollEvery(t *testing.T, d time.Duration) {
	tuneOf(t).settingsPoll.Set(d)
	t.Cleanup(func() { tuneOf(t).settingsPoll.Set(0) })
}

func TestTheSettingsResourceIsPolledAndChecked(t *testing.T) {
	t.Parallel()
	pollEvery(t, 50*time.Millisecond)
	_, ts := postgresApp(t, []Interface{Tuned{}, Ovr{}}, plugSettings(sMax), plugSettingsResource("ovrs"))
	if c, b := send(t, "POST", ts.URL+"/ovrs", `{"key":"nope.no.key","value":"7"}`, ""); c != 422 {
		t.Fatalf("unknown key: %d %s", c, b)
	}
	c, b := send(t, "POST", ts.URL+"/ovrs", `{"key":"t.api.max_page","value":"9","status":"off"}`, "")
	if c != 201 {
		t.Fatalf("set (off): %d %s", c, b)
	}
	var made struct{ ID string }
	_ = json.Unmarshal([]byte(b), &made)
	time.Sleep(300 * time.Millisecond) // six polls: a row that is not active is never read
	if _, b := send(t, "POST", ts.URL+"/tuneds", `{}`, ""); strings.Contains(b, `"tag":"9"`) {
		t.Fatalf("a row whose status is not active was read: %s", b)
	}
	if c, b = send(t, "PATCH", ts.URL+"/ovrs/"+made.ID, `{"value":"7","status":"active"}`, "", "If-Match", `"1.z0"`); c != 200 {
		t.Fatalf("activate: %d %s", c, b)
	}
	for end := time.Now().Add(pgtest.Patience); ; time.Sleep(20 * time.Millisecond) {
		if _, b := send(t, "POST", ts.URL+"/tuneds", `{}`, ""); strings.Contains(b, `"tag":"7"`) {
			break
		} else if time.Now().After(end) {
			t.Fatalf("the override was not read in %v: %s", pgtest.Patience, b)
		}
	}
}

func TestTheSettingsResourceShapeRefusesTheStart(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		rs   []Interface
		opts []Option
		want string
	}{
		"no such resource": {[]Interface{Tuned{}}, []Option{plugSettingsResource("ovrs")}, `no resource "ovrs"`},
		"bad fields":       {[]Interface{BadOvr{}}, []Option{plugSettingsResource("bad_ovrs")}, "must be Unique"},
		"no active":        {[]Interface{BadOvr{}}, []Option{plugSettingsResource("bad_ovrs")}, "Enum with the value active"},
	} {
		_, err := pgNew(t, tc.rs, append(allowAllSeed(tc.rs), append(tc.opts, plugSettings(sMax))...)...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	many := make([]AnySetting, 0, maxSettingKeys+1)
	for i := range maxSettingKeys + 1 {
		many = append(many, &Setting[bool]{Key: "t.many." + strings.Repeat("a", 1) + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676))})
	}
	if _, err := pgNew(t, []Interface{Ovr{}}, append(allowAllSeed([]Interface{Ovr{}}), plugSettings(many...), plugSettingsResource("ovrs"))...); err == nil || !strings.Contains(err.Error(), "at most 1000") {
		t.Errorf("1,001 settings: %v", err)
	}
}

func TestThePollReadsEveryPageOfTheRows(t *testing.T) {
	t.Parallel()
	pollEvery(t, 50*time.Millisecond)
	const n = settingsPage*2 + 5 // three pages
	decls := make([]AnySetting, n)
	for i := range decls {
		decls[i] = &Setting[int]{Key: fmt.Sprintf("t.bulk.k%03d", i), Default: 1, Min: 1, Max: 1000, Live: true}
	}
	a, ts := postgresApp(t, []Interface{Ovr{}}, plugSettings(decls...), plugSettingsResource("ovrs"))
	for i := range decls {
		if c, b := send(t, "POST", ts.URL+"/ovrs", fmt.Sprintf(`{"key":"t.bulk.k%03d","value":"7"}`, i), ""); c != 201 {
			t.Fatalf("row %d: %d %s", i, c, b)
		}
	}
	for end := time.Now().Add(pgtest.Patience); ; time.Sleep(20 * time.Millisecond) {
		if _, ok := a.snap.value(fmt.Sprintf("t.bulk.k%03d", n-1), true); ok {
			break
		} else if time.Now().After(end) {
			t.Fatalf("the last of %d rows was not read in %v", n, pgtest.Patience)
		}
	}
	for i := range decls {
		if _, ok := a.snap.value(fmt.Sprintf("t.bulk.k%03d", i), true); !ok {
			t.Fatalf("row %d was not read", i)
		}
	}
}

// HidOvr is a resource of the overrides with the Bool redacted that contrib/settings keeps, open to every request.
type HidOvr struct{ Schema }

func (HidOvr) Fields() []Field {
	return []Field{String("key").MaxLen(100).Unique(), String("value").MaxLen(100), Enum("status").Values("active", "off").Default("active"), Bool("redacted").Default(true)}
}

// At New, core stamps each row's redacted from the declaration of its key now (a qualified row by its base key): a row stored while the
// key was open is redacted once a release marks the key Redacted or no longer declares it, and open again under a release that declares
// it open.
func TestNewStampsRedactedFromTheDeclarationNow(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	open := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a"}, Live: true}
	hidden := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a"}, Live: true, Redacted: true}
	schemas := []Interface{HidOvr{}}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(allowAllSeed(schemas), plugSettingsResource("hid_ovrs"))...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	exec(t, u, out.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	release := func(decls ...AnySetting) *httptest.Server {
		opts := append(allowAllSeed(schemas), WithPool(pool), plugSettingsResource("hid_ovrs"))
		if len(decls) > 0 {
			opts = append(opts, plugSettings(decls...))
		}
		a, err := New(schemas, opts...)
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(a)
		t.Cleanup(func() { ts.Close(); a.Close() })
		return ts
	}
	c, b := send(t, "POST", release(open).URL+"/hid_ovrs", `{"key":"t.net.hosts@eu","value":"\"a\"","redacted":true}`, "")
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(b), &rec); c != 201 || err != nil {
		t.Fatalf("create: %d %s", c, b)
	}
	for i, step := range []struct {
		decls []AnySetting
		want  bool
	}{{[]AnySetting{open}, false}, {[]AnySetting{hidden}, true}, {[]AnySetting{open}, false}, {nil, true}} {
		c, b := send(t, "GET", release(step.decls...).URL+"/hid_ovrs/"+rec.ID, "", "")
		var got struct{ Redacted bool }
		if err := json.Unmarshal([]byte(b), &got); c != 200 || err != nil || got.Redacted != step.want {
			t.Errorf("release %d: %d %s, want redacted %v", i, c, b, step.want)
		}
	}
}

// BndOvr is a resource of the overrides whose status has out_of_bounds, as contrib/settings declares it.
type BndOvr struct{ Schema }

func (BndOvr) Fields() []Field {
	return []Field{String("key").MaxLen(100).Unique(), String("value").MaxLen(100), Enum("status").Values("active", "off", "out_of_bounds").Default("active")}
}

// D50: at New, core marks an active row whose value the declaration of its key now refuses (a release narrowed the bounds, or no longer
// declares the key) out_of_bounds, in one update that moves its version, and a release whose bounds take the value again turns it back to
// active and has it in force from the start, a setting that is not Live too. A row that is off stays off.
func TestNewStampsAnOverrideOutOfTheBoundsNotInForce(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	wide := &Setting[int]{Key: "t.api.limit", Default: 1, Min: 1, Max: 100}
	narrow := &Setting[int]{Key: "t.api.limit", Default: 1, Min: 1, Max: 10}
	schemas := []Interface{BndOvr{}}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(allowTables(schemas...), plugSettingsResource("bnd_ovrs"))...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	exec(t, u, out.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	release := func(decls ...AnySetting) (*App, *httptest.Server) {
		opts := append(allowTables(schemas...), WithPool(pool), plugSettingsResource("bnd_ovrs"))
		if len(decls) > 0 {
			opts = append(opts, plugSettings(decls...))
		}
		a, err := New(schemas, opts...)
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(a)
		t.Cleanup(func() { ts.Close(); a.Close() })
		return a, ts
	}
	_, ts := release(wide)
	ids := map[string]string{}
	for key, body := range map[string]string{"on": `{"key":"t.api.limit","value":"50"}`, "off": `{"key":"t.api.limit@eu","value":"50","status":"off"}`} {
		c, b := send(t, "POST", ts.URL+"/bnd_ovrs", body, "")
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(b), &rec); c != 201 || err != nil {
			t.Fatalf("create %s: %d %s", key, c, b)
		}
		ids[key] = rec.ID
	}
	version := 1
	for i, step := range []struct {
		decls  []AnySetting
		status string
		value  any // the value in force from the start, nil for the default
	}{{[]AnySetting{narrow}, "out_of_bounds", nil}, {[]AnySetting{narrow}, "out_of_bounds", nil}, {[]AnySetting{wide}, "active", 50}, {nil, "out_of_bounds", nil}, {[]AnySetting{wide}, "active", 50}} {
		a, ts := release(step.decls...)
		for key, want := range map[string]string{"on": step.status, "off": "off"} {
			c, b := send(t, "GET", ts.URL+"/bnd_ovrs/"+ids[key], "", "")
			var got struct {
				Status  string
				Version int
			}
			if err := json.Unmarshal([]byte(b), &got); c != 200 || err != nil || got.Status != want {
				t.Errorf("release %d, row %s: %d %s, want status %s", i, key, c, b, want)
			}
			if key == "on" {
				if moved := i != 1; moved != (got.Version > version) {
					t.Errorf("release %d: version %d after %d, want moved %v", i, got.Version, version, moved)
				}
				version = got.Version
			}
		}
		if a.snap == nil {
			continue
		}
		if v, ok := a.snap.value("t.api.limit", false); step.value == nil && ok || step.value != nil && v != step.value {
			t.Errorf("release %d: the value in force from the start is %v (%v), want %v", i, v, ok, step.value)
		}
	}
}

// bndLimit is the Live setting whose Committed BndPeek's Hook reads.
var bndLimit = &Setting[int]{Key: "t.api.bnd", Default: 1, Min: 1, Max: 100, Live: true}

// BndPeek is a resource whose Hook writes Committed of bndLimit into tag on a create.
type BndPeek struct{ Schema }

func (BndPeek) Fields() []Field { return []Field{String("tag").MaxLen(50).Optional()} }
func (BndPeek) Hook() Hook {
	return func(ctx context.Context, _ Request, rec map[string]any) error {
		v, err := bndLimit.Committed(ctx)
		rec["tag"] = fmt.Sprint(v)
		return err
	}
}

// L1 of 18.24: Committed reads the rows Get reads. In a rolling deploy a narrower release that starts later stamps the row out_of_bounds;
// this release's bounds still take its value, so it is in force here, and Committed in a Hook answers it, not the default.
func TestCommittedReadsAnOutOfBoundsRowItsBoundsTake(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	narrow := &Setting[int]{Key: bndLimit.Key, Default: 1, Min: 1, Max: 10, Live: true}
	schemas := []Interface{BndOvr{}, BndPeek{}}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(allowTables(schemas...), plugSettingsResource("bnd_ovrs"))...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	exec(t, u, out.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	release := func(s AnySetting) *httptest.Server {
		a, err := New(schemas, append(allowTables(schemas...), WithPool(pool), plugSettingsResource("bnd_ovrs"), plugSettings(s))...)
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(a)
		t.Cleanup(func() { ts.Close(); a.Close() })
		return ts
	}
	wide := release(bndLimit)
	c, b := send(t, "POST", wide.URL+"/bnd_ovrs", `{"key":"t.api.bnd","value":"50"}`, "")
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(b), &rec); c != 201 || err != nil {
		t.Fatalf("create: %d %s", c, b)
	}
	release(narrow)
	if _, b := send(t, "GET", wide.URL+"/bnd_ovrs/"+rec.ID, "", ""); !strings.Contains(b, `"status":"out_of_bounds"`) {
		t.Fatalf("after the narrow start: %s, want out_of_bounds", b)
	}
	if _, b := send(t, "POST", wide.URL+"/bnd_peeks", `{}`, ""); !strings.Contains(b, `"tag":"50"`) {
		t.Errorf("Committed in a Hook of the wide release: %s, want the stored 50", b)
	}
}

// A row stamped open (by an older release, in a rolling deploy) whose key this release declares Redacted shows no value on a get or a
// list, to every caller: the release's own declaration can only hide more. A row of an open key still shows its value.
func TestAStaleOpenStampOfARedactedKeyHidesTheValue(t *testing.T) {
	t.Parallel()
	hidden := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a", "b"}, Live: true, Redacted: true}
	open := &Setting[string]{Key: "t.net.port", Default: "a", OneOf: []string{"a", "b"}, Live: true}
	a, err := pgNew(t, []Interface{HidOvr{}}, append(allowAllSeed([]Interface{HidOvr{}}), plugSettingsResource("hid_ovrs"), plugSettings(hidden, open))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	ids := map[string]string{}
	for _, key := range []string{"t.net.hosts", "t.net.port"} {
		c, b := send(t, "POST", ts.URL+"/hid_ovrs", `{"key":"`+key+`","value":"\"b\"","redacted":false}`, "")
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(b), &rec); c != 201 || err != nil {
			t.Fatalf("create %s: %d %s", key, c, b)
		}
		ids[key] = rec.ID
	}
	for key, want := range map[string]bool{"t.net.hosts": false, "t.net.port": true} {
		c, b := send(t, "GET", ts.URL+"/hid_ovrs/"+ids[key], "", "")
		var got map[string]any
		if err := json.Unmarshal([]byte(b), &got); c != 200 || err != nil {
			t.Fatalf("get %s: %d %s", key, c, b)
		}
		if _, has := got["value"]; has != want {
			t.Errorf("get %s: value shown %v, want %v: %s", key, has, want, b)
		}
	}
	c, b := send(t, "GET", ts.URL+"/hid_ovrs", "", "")
	var list struct{ Items []map[string]any }
	if err := json.Unmarshal([]byte(b), &list); c != 200 || err != nil || len(list.Items) != 2 {
		t.Fatalf("list: %d %s", c, b)
	}
	for _, it := range list.Items {
		if _, has := it["value"]; has != (it["key"] == "t.net.port") {
			t.Errorf("list: %v", it)
		}
	}
}

// flaky answers the first read with 9, then fails reads until ok is closed, then answers 11.
type flaky struct {
	calls atomic.Int32
	ok    chan struct{}
}

func (f *flaky) load(context.Context) (map[string]json.RawMessage, error) {
	if f.calls.Add(1) == 1 {
		return map[string]json.RawMessage{"t.api.max_page": json.RawMessage(`9`)}, nil
	}
	select {
	case <-f.ok:
		return map[string]json.RawMessage{"t.api.max_page": json.RawMessage(`11`)}, nil
	default:
		return nil, errors.New("the database is away")
	}
}

func TestAFailedPollKeepsTheValuesInForce(t *testing.T) {
	t.Parallel()
	pollEvery(t, 20*time.Millisecond)
	f := &flaky{ok: make(chan struct{})}
	snap, err := newSettingSnap(context.Background(), []settingDecl{sMax.decl()}, f)
	if err != nil {
		t.Fatal(err)
	}
	stop := pollSettings(f, snap, tuneOf(t).settings())
	defer stop()
	ctx := withSettings(context.Background(), snap)
	for f.calls.Load() < 5 { // at least four reads have failed
		time.Sleep(10 * time.Millisecond)
	}
	if got := sMax.Get(ctx); got != 9 {
		t.Fatalf("after failed reads the value is %d, want the 9 in force", got)
	}
	close(f.ok)
	for end := time.Now().Add(pgtest.Patience); sMax.Get(ctx) != 11; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the poll did not recover")
		}
	}
}
