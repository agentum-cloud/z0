// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
)

type fakeSource struct {
	m   map[string]json.RawMessage
	err error
}

func (f fakeSource) load(context.Context) (map[string]json.RawMessage, error) { return f.m, f.err }

var (
	sMax = &Setting[int]{Key: "t.api.max_page", Default: 50, Min: 1, Max: 100, Live: true}
	sDur = &Setting[time.Duration]{Key: "t.api.wait", Default: 2 * time.Second, Min: time.Second, Max: time.Minute, Live: true}
	sOn  = &Setting[bool]{Key: "t.api.on", Default: true, Live: true}
	sTag = &Setting[string]{Key: "t.api.mode", Default: "a", OneOf: []string{"a", "b"}, Live: true}
	sFix = &Setting[int]{Key: "t.api.fixed", Default: 5, Min: 1, Max: 9}
	sSgn = &Setting[time.Duration]{Key: "t.api.signed", Default: 0, Min: -time.Minute, Max: time.Minute, Live: true}
)

func snapOf(t testing.TB, m map[string]string, ss ...AnySetting) context.Context {
	t.Helper()
	var ds []settingDecl
	for _, s := range ss {
		ds = append(ds, s.decl())
	}
	raw := map[string]json.RawMessage{}
	for k, v := range m {
		raw[k] = json.RawMessage(v)
	}
	n, err := newSettingSnap(context.Background(), ds, fakeSource{m: raw})
	if err != nil {
		t.Fatal(err)
	}
	return withSettings(context.Background(), n)
}

func logs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&b, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &b
}

// Each wrong declaration refuses the start: New says why and every command exits 2.
func TestAWrongSettingRefusesTheStart(t *testing.T) {
	t.Parallel()
	dup := &Setting[int]{Key: "t.api.max_page", Default: 1, Min: 1, Max: 2}
	for _, c := range []struct {
		name, want string
		opt        Option
	}{
		{"key of two words", "three words", plugSettings(&Setting[bool]{Key: "t.on"})},
		{"key in upper case", "three words", plugSettings(&Setting[bool]{Key: "t.api.On"})},
		{"key too long", "at most 100", plugSettings(&Setting[bool]{Key: "t.api." + strings.Repeat("a", 100)})},
		{"key of four words", "three words", plugSettings(&Setting[bool]{Key: "t.api.on.x"})},
		{"qualified key", "three words", plugSettings(&Setting[bool]{Key: "t.api.on@q"})},
		{"core's word", "z0 is core's", plugSettings(&Setting[bool]{Key: "z0.api.on"})},
		{"default under Min", "the default 0 is outside 1 to 100", plugSettings(&Setting[int]{Key: "t.api.n", Min: 1, Max: 100})},
		{"default over Max", "the default 101 is outside", plugSettings(&Setting[int]{Key: "t.api.n", Default: 101, Min: 1, Max: 100})},
		{"no bounds", "Min below Max", plugSettings(&Setting[int]{Key: "t.api.n"})},
		{"Min equals Max", "Min below Max", plugSettings(&Setting[int]{Key: "t.api.n", Min: 3, Max: 3, Default: 3})},
		{"number with OneOf", "not OneOf", plugSettings(&Setting[int]{Key: "t.api.n", Default: 1, Min: 1, Max: 2, OneOf: []int{1}})},
		{"string without OneOf", "needs OneOf", plugSettings(&Setting[string]{Key: "t.api.s"})},
		{"string default outside OneOf", `the default "c" is not in OneOf`, plugSettings(&Setting[string]{Key: "t.api.s", Default: "c", OneOf: []string{"a"}})},
		{"string with Min", "not Min and Max", plugSettings(&Setting[string]{Key: "t.api.s", Default: "a", OneOf: []string{"a"}, Min: "a"})},
		{"bool with Max", "no Min, Max or OneOf", plugSettings(&Setting[bool]{Key: "t.api.b", Max: true})},
		{"duration under a millisecond", "whole milliseconds", plugSettings(&Setting[time.Duration]{Key: "t.api.d", Default: time.Second, Min: time.Millisecond / 2, Max: time.Minute})},
		{"nil setting", "nil setting", plugSettings(nil)},
		{"nil pointer", "nil setting", plugSettings((*Setting[int])(nil))},
		{"key twice", `"t.api.max_page" is declared twice`, plugSettings(sMax, dup)},
		{"same setting twice", "declared twice", plugSettings(sMax, sMax)},
	} {
		if _, err := pgNew(t, []Interface{Memo{}}, append(allowAllSeed([]Interface{Memo{}}), c.opt)...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: New: %v", c.name, err)
		}
		for _, cmd := range [][]string{{"ddl"}, {"serve"}} {
			var o, e syncBuffer
			ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
			code := run(ctx, cmd, pgEnv(t, []Interface{Memo{}}), strings.NewReader(""), &o, &e, []Interface{Memo{}}, append(allowAllSeed([]Interface{Memo{}}), c.opt)...)
			cancel()
			if code != 2 || !strings.Contains(e.String(), c.want) {
				t.Errorf("%s: %v: exit %d: %s", c.name, cmd, code, e.String())
			}
		}
	}
}

// Two modules that declare one key are refused, in two WithSettings calls as in one.
func TestAKeyOfTwoModulesIsRefused(t *testing.T) {
	t.Parallel()
	dup := &Setting[int]{Key: "t.api.max_page", Default: 1, Min: 1, Max: 2}
	_, err := pgNew(t, []Interface{Memo{}}, append(allowAllSeed([]Interface{Memo{}}), plugSettings(sMax), plugSettings(dup))...)
	if err == nil || !strings.Contains(err.Error(), "declared twice") || exitCode(err) != 2 {
		t.Fatalf("%v", err)
	}
	if _, err := pgNew(t, []Interface{Memo{}}, append(allowAllSeed([]Interface{Memo{}}), plugSettings(sMax, sDur, sOn, sTag, sFix))...); err != nil {
		t.Fatalf("right declarations are refused: %v", err)
	}
}

//testhygiene:serial slog.SetDefault: it reads the process log
func TestGetWithoutASnapshotIsTheDefault(t *testing.T) {
	b := logs(t)
	ctx := context.Background()
	if sMax.Get(ctx) != 50 || sDur.Get(ctx) != 2*time.Second || !sOn.Get(ctx) || sTag.Get(ctx) != "a" {
		t.Fatal("the default is not answered")
	}
	if b.Len() != 0 {
		t.Fatalf("a context with no settings logged: %s", b)
	}
}

func TestGetAnswersAStoredValueWithinTheBounds(t *testing.T) {
	t.Parallel()
	ctx := snapOf(t, map[string]string{"t.api.max_page": "7", "t.api.wait": "1500", "t.api.on": "false", "t.api.mode": `"b"`}, sMax, sDur, sOn, sTag)
	if sMax.Get(ctx) != 7 || sDur.Get(ctx) != 1500*time.Millisecond || sOn.Get(ctx) || sTag.Get(ctx) != "b" {
		t.Fatalf("%v %v %v %v", sMax.Get(ctx), sDur.Get(ctx), sOn.Get(ctx), sTag.Get(ctx))
	}
	if sMax.Get(snapOf(t, nil, sMax)) != 50 {
		t.Fatal("a setting with no stored value is not its default")
	}
}

// The bounds are the declaration of now: a value stored under a wider one is ignored once, with one line for the key and value.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestGetIgnoresAValueOutsideTheBoundsOfNow(t *testing.T) {
	b := logs(t)
	narrow := &Setting[int]{Key: "t.api.max_page", Default: 20, Min: 1, Max: 30, Live: true}
	ctx := snapOf(t, map[string]string{"t.api.max_page": "80"}, narrow)
	for range 3 {
		if got := narrow.Get(ctx); got != 20 {
			t.Fatalf("a value over the bound is answered: %d", got)
		}
	}
	if n := strings.Count(b.String(), "t.api.max_page"); n != 1 || !strings.Contains(b.String(), "must be at most 30") {
		t.Fatalf("%d lines: %s", n, b)
	}
}

//testhygiene:serial slog.SetDefault: it reads the process log
func TestGetIgnoresAValueThatDoesNotDecode(t *testing.T) {
	logs(t)
	for _, c := range []struct {
		s    AnySetting
		key  string
		bad  string
		want any
	}{
		{sMax, "t.api.max_page", `"7"`, 50}, {sMax, "t.api.max_page", `7.5`, 50}, {sMax, "t.api.max_page", `null`, 50}, {sMax, "t.api.max_page", `{`, 50},
		{sMax, "t.api.max_page", `0`, 50}, {sMax, "t.api.max_page", `101`, 50}, {sMax, "t.api.max_page", `99999999999999999999`, 50},
		{sOn, "t.api.on", `0`, true}, {sOn, "t.api.on", `null`, true},
		{sTag, "t.api.mode", `"c"`, "a"}, {sTag, "t.api.mode", `1`, "a"}, {sTag, "t.api.mode", `null`, "a"},
		{sDur, "t.api.wait", `5`, 2 * time.Second}, {sDur, "t.api.wait", `"2s"`, 2 * time.Second}, {sDur, "t.api.wait", `1500.5`, 2 * time.Second},
		{sDur, "t.api.wait", `9223372036854775807`, 2 * time.Second}, {sDur, "t.api.wait", `61000`, 2 * time.Second},
		// as milliseconds these times 1e6 wrap to 4.584 s and -4.584 s, inside the bounds: the guard must refuse them, not the bounds
		{sDur, "t.api.wait", `288230376151716328`, 2 * time.Second}, {sSgn, "t.api.signed", `-288230376151716328`, time.Duration(0)},
		{sDur, "t.api.wait", `9223372036855`, 2 * time.Second}, // one millisecond over the most a Duration holds
	} {
		ctx := snapOf(t, map[string]string{c.key: c.bad}, c.s)
		var got any
		switch s := c.s.(type) {
		case *Setting[int]:
			got = s.Get(ctx)
		case *Setting[bool]:
			got = s.Get(ctx)
		case *Setting[string]:
			got = s.Get(ctx)
		case *Setting[time.Duration]:
			got = s.Get(ctx)
		}
		if got != c.want {
			t.Errorf("%s = %s answered %v", c.key, c.bad, got)
		}
	}
}

// A setting that is not Live keeps the value read at the start when the values are swapped; a Live one follows.
func TestARestartSettingKeepsTheStartValue(t *testing.T) {
	t.Parallel()
	ds := []settingDecl{sFix.decl(), sMax.decl()}
	n, err := newSettingSnap(context.Background(), ds, fakeSource{m: map[string]json.RawMessage{"t.api.fixed": json.RawMessage("3"), "t.api.max_page": json.RawMessage("3")}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := withSettings(context.Background(), n)
	n.swap(context.Background(), map[string]json.RawMessage{"t.api.fixed": json.RawMessage("8"), "t.api.max_page": json.RawMessage("8")})
	if sFix.Get(ctx) != 3 || sMax.Get(ctx) != 8 {
		t.Fatalf("fixed %d, live %d", sFix.Get(ctx), sMax.Get(ctx))
	}
	n.swap(context.Background(), map[string]json.RawMessage{})
	if sFix.Get(ctx) != 3 || sMax.Get(ctx) != 50 {
		t.Fatalf("after a reset: fixed %d, live %d", sFix.Get(ctx), sMax.Get(ctx))
	}
}

// A Setting not given to WithSettings, or another Setting with a registered key, answers its default and logs once.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestASettingNotRegisteredAnswersItsDefault(t *testing.T) {
	b := logs(t)
	other := &Setting[int]{Key: "t.api.max_page", Default: 9, Min: 1, Max: 100, Live: true}
	ctx := snapOf(t, map[string]string{"t.api.max_page": "7"}, sMax)
	if sFix.Get(ctx) != 5 || other.Get(ctx) != 9 || other.Get(ctx) != 9 || sMax.Get(ctx) != 7 {
		t.Fatal("a setting that is not registered answered a stored value")
	}
	if n := strings.Count(b.String(), "not registered"); n != 2 {
		t.Fatalf("%d lines: %s", n, b)
	}
}

// A Setting not given to WithSettings is held to the same declaration rules at its first Get: an invalid one panics with the text the
// start would refuse it with, a valid one answers its default.
func TestAnInvalidUnregisteredSettingPanicsAtGet(t *testing.T) {
	t.Parallel()
	ctx := snapOf(t, nil, sMax)
	bad := &Setting[int]{Key: "t.api.unreg", Default: 5, Min: 9, Max: 9}
	want := bad.declFault().Error()
	for range 2 { // the second Get answers from the cache and still panics
		func() {
			defer func() {
				if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), want) {
					t.Fatalf("recovered %v, want %q", r, want)
				}
			}()
			bad.Get(ctx)
		}()
	}
	if v := (&Setting[int]{Key: "t.api.ok", Default: 5, Min: 1, Max: 9}).Get(ctx); v != 5 {
		t.Fatalf("a valid unregistered setting answered %d", v)
	}
}

func TestAnUnreadableStoreRefusesTheStart(t *testing.T) {
	t.Parallel()
	_, err := newSettingSnap(context.Background(), nil, fakeSource{err: errors.New("down")})
	if err == nil || !strings.Contains(err.Error(), "reading the settings: down") {
		t.Fatalf("%v", err)
	}
}

// CheckSetting points at /value and names the bound.
func TestCheckSettingPointsAtTheValue(t *testing.T) {
	t.Parallel()
	ctx := snapOf(t, nil, sMax, sDur, sOn, sTag)
	for _, c := range []struct{ key, raw, want string }{
		{"t.api.max_page", "101", "/value: must be at most 100"},
		{"t.api.max_page", "0", "/value: must be at least 1"},
		{"t.api.max_page", `"7"`, "/value: must be an integer"},
		{"t.api.max_page@acme", "101", "/value: must be at most 100"},
		{"t.api.wait", "999", "/value: must be at least 1000 ms"},
		{"t.api.mode", `"z"`, `/value: must be one of ["a" "b"]`},
		{"t.api.on", "1", "/value: must be true or false"},
		{"t.api.nope", "1", `/value: "t.api.nope" is no setting`},
		{"t.api.max_page@A", "5", "/value: the qualifier"},
		{"t.api.max_page@" + strings.Repeat("a", 65), "5", "/value: the qualifier"},
		{"t.api.max_page@", "5", "/value: the qualifier"},
	} {
		var f *settingFault
		err := CheckSetting(ctx, c.key, json.RawMessage(c.raw))
		if !errors.As(err, &f) || f.path != "/value" || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s = %s: %v", c.key, c.raw, err)
		}
	}
	for _, c := range [][2]string{{"t.api.max_page", "100"}, {"t.api.max_page@a-b_1", "1"}, {"t.api.wait", "1000"}, {"t.api.mode", `"b"`}, {"t.api.on", "false"}} {
		if err := CheckSetting(ctx, c[0], json.RawMessage(c[1])); err != nil {
			t.Errorf("%s = %s: %v", c[0], c[1], err)
		}
	}
	if err := CheckSetting(context.Background(), "t.api.on", json.RawMessage("true")); err == nil {
		t.Error("a context of no app checked a setting")
	}
}

// A qualified key is read by agentum-erp; Get reads only the unqualified key.
func TestGetReadsOnlyTheUnqualifiedKey(t *testing.T) {
	t.Parallel()
	ctx := snapOf(t, map[string]string{"t.api.max_page@acme": "7"}, sMax)
	if sMax.Get(ctx) != 50 {
		t.Fatal("Get read a qualified key")
	}
}

//testhygiene:serial slog.SetDefault: it reads the process log
func TestTheLogOfARedactedSettingHoldsNeitherItsValueNorItsBound(t *testing.T) {
	b := logs(t)
	narrow := &Setting[string]{Key: "t.api.hosts", Default: "a", OneOf: []string{"a"}, Redacted: true, Live: true}
	ctx := snapOf(t, map[string]string{"t.api.hosts": `"secret-host"`}, narrow)
	if got := narrow.Get(ctx); got != "a" {
		t.Fatalf("a value outside the bounds is answered: %q", got)
	}
	if !strings.Contains(b.String(), "t.api.hosts") || strings.Contains(b.String(), "secret-host") {
		t.Fatalf("the log line names the key and not the value: %s", b)
	}
}

func TestTheRefusalOfARedactedSettingNamesNeitherTheValueNorTheAllowedOnes(t *testing.T) {
	t.Parallel()
	hosts := &Setting[string]{Key: "t.api.hosts", Default: "internal.example", OneOf: []string{"internal.example", "b.example"}, Redacted: true, Live: true}
	port := &Setting[int]{Key: "t.api.port", Default: 7431, Min: 7000, Max: 7999, Redacted: true, Live: true}
	ctx := snapOf(t, nil, hosts, port)
	for key, raw := range map[string]string{"t.api.hosts": `"evil.example"`, "t.api.port": `8123`} {
		err := CheckSetting(ctx, key, json.RawMessage(raw))
		var f *settingFault
		if !errors.As(err, &f) || f.path != "/value" {
			t.Fatalf("%s: %v", key, err)
		}
		for _, w := range []string{"internal.example", "b.example", "evil.example", "7431", "7000", "7999", "8123"} {
			if strings.Contains(err.Error(), w) {
				t.Errorf("%s: the refusal names %q: %v", key, w, err)
			}
		}
	}
	bad := &Setting[string]{Key: "t.api.hosts", Default: "zz.example", OneOf: []string{"a.example"}, Redacted: true}
	if err := bad.declFault(); err == nil || strings.Contains(err.Error(), "zz.example") {
		t.Errorf("the start refusal names the default: %v", err)
	}
	badN := &Setting[int]{Key: "t.api.port", Default: 7431, Min: 1, Max: 2, Redacted: true}
	if err := badN.declFault(); err == nil || strings.Contains(err.Error(), "7431") {
		t.Errorf("the start refusal names the default: %v", err)
	}
}

// Get is a map read and a type assertion: no allocation, whatever the kind and whether the value is stored, refused, restart or not registered.
//
//testhygiene:serial slog.SetDefault: it reads the process log; testing.AllocsPerRun panics while a parallel test runs
func TestGetAllocatesNothing(t *testing.T) {
	logs(t)
	other := &Setting[int]{Key: "t.api.max_page", Default: 9, Min: 1, Max: 100}
	ctx := snapOf(t, map[string]string{"t.api.max_page": "7", "t.api.wait": "3000", "t.api.on": "false", "t.api.mode": `"b"`, "t.api.fixed": "3", "t.api.signed": "x"},
		sMax, sDur, sOn, sTag, sFix, sSgn)
	empty := snapOf(t, nil, sMax)
	for name, get := range map[string]func(){
		"int":          func() { _ = sMax.Get(ctx) },
		"duration":     func() { _ = sDur.Get(ctx) },
		"bool":         func() { _ = sOn.Get(ctx) },
		"string":       func() { _ = sTag.Get(ctx) },
		"restart":      func() { _ = sFix.Get(ctx) },
		"refused":      func() { _ = sSgn.Get(ctx) },
		"not stored":   func() { _ = sMax.Get(empty) },
		"unregistered": func() { _ = other.Get(ctx) },
		"no snapshot":  func() { _ = sMax.Get(context.Background()) },
	} {
		if n := testing.AllocsPerRun(100, get); n != 0 {
			t.Errorf("%s: Get allocates %v times", name, n)
		}
	}
}

func BenchmarkGet(b *testing.B) {
	ctx := snapOf(b, map[string]string{"t.api.max_page": "7", "t.api.wait": "3000"}, sMax, sDur)
	b.ReportAllocs()
	for b.Loop() {
		_ = sMax.Get(ctx)
		_ = sDur.Get(ctx)
	}
}

// A bad value is logged once for a key and value however many swaps carry it, and the line holds at most 64 bytes of it.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestARefusedValueIsLoggedOnceAndCut(t *testing.T) {
	b := logs(t)
	big := `"` + strings.Repeat("x", 1<<20) + `"`
	n, err := newSettingSnap(context.Background(), []settingDecl{sMax.decl()}, fakeSource{m: map[string]json.RawMessage{"t.api.max_page": json.RawMessage(big)}})
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		n.swap(context.Background(), map[string]json.RawMessage{"t.api.max_page": json.RawMessage(big)})
	}
	if c := strings.Count(b.String(), "t.api.max_page"); c != 1 || b.Len() > 1000 {
		t.Fatalf("%d lines, %d bytes", c, b.Len())
	}
	n.swap(context.Background(), map[string]json.RawMessage{"t.api.max_page": json.RawMessage(`"y"`)})
	if c := strings.Count(b.String(), "t.api.max_page"); c != 2 {
		t.Fatalf("another bad value is not logged: %d lines", c)
	}
}

// cut keeps whole characters: a value of two-byte characters cut inside one backs off to the character before.
func TestCutKeepsWholeCharacters(t *testing.T) {
	t.Parallel()
	if got, want := cut(strings.Repeat("é", 40), 63), strings.Repeat("é", 31)+"..."; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	if got := cut("short", 64); got != "short" {
		t.Fatalf("%q", got)
	}
}

// The startup tier is one list: z0.http. and z0.db. keys, and no other.
func TestIsStartupSetting(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]bool{"z0.http.listen": true, "z0.db.pool_max": true, "z0.api.max_page": false, "shop.http.x": false, "z0.httpx": false} {
		if got := IsStartupSetting(key); got != want {
			t.Errorf("IsStartupSetting(%q) = %v, want %v", key, got, want)
		}
	}
}
