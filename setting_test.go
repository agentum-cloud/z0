// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- setting ----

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

// A key of 100 characters and a qualifier of 64 are the longest there are, and are taken.
func TestTheLongestKeyOfASettingIsTaken(t *testing.T) {
	t.Parallel()
	s := &Setting[bool]{Key: "t.api_2.a" + strings.Repeat("9_", 45) + "z"}
	if err := s.declFault(); len(s.Key) != 100 || err != nil {
		t.Errorf("a key of %d characters: %v", len(s.Key), err)
	}
	if err := CheckSetting(snapOf(t, nil, s), s.Key+"@"+strings.Repeat("a-9_", 16), json.RawMessage("true")); err != nil {
		t.Errorf("a qualifier of 64 characters: %v", err)
	}
}

// LookupSetting is the declaration of a key, whichever qualifier it carries, and false for a key nobody declared.
func TestLookupSettingSaysTheDeclaration(t *testing.T) {
	t.Parallel()
	hidden := &Setting[bool]{Key: "t.api.hidden", Redacted: true}
	ctx := snapOf(t, nil, sMax, hidden)
	for key, want := range map[string]SettingInfo{
		"t.api.max_page": {Key: "t.api.max_page", Live: true}, "t.api.max_page@acme": {Key: "t.api.max_page", Live: true}, "t.api.hidden": {Key: "t.api.hidden", Redacted: true},
	} {
		if got, ok := LookupSetting(ctx, key); !ok || got != want {
			t.Errorf("%s: %+v %v, want %+v", key, got, ok, want)
		}
	}
	if got, ok := LookupSetting(ctx, "t.api.nope"); ok {
		t.Errorf("a key nobody declared: %+v", got)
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

// ---- setting_committed ----

// Peek is a resource whose Hook writes Committed of sMax into tag on a create.
type Peek struct{ Schema }

func (Peek) Fields() []Field { return []Field{String("tag").MaxLen(50).Optional()} }
func (Peek) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		v, err := sMax.Committed(ctx)
		rec["tag"] = fmt.Sprint(v)
		return err
	}
}

// Committed answers, for each of its branches: Default with no snapshot; Get's value with no source, for a setting not registered and
// for one that is not Live; the source read now (not the snapshot) for a source that is no resource, Default for a value that does not
// decode and Default with the error for a read that fails.
func TestCommittedOfASourceThatIsNoResource(t *testing.T) {
	t.Parallel()
	bg := context.Background()
	if v, err := sMax.Committed(bg); v != 50 || err != nil {
		t.Errorf("no snapshot: %d %v, want the default", v, err)
	}
	none, err := newSettingSnap(bg, []settingDecl{sMax.decl()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := sMax.Committed(withSettings(bg, none)); v != 50 || err != nil {
		t.Errorf("no source: %d %v, want the default", v, err)
	}
	m := map[string]json.RawMessage{"t.api.max_page": json.RawMessage(`9`), "t.api.fixed": json.RawMessage(`7`)}
	src := &fakeSource{m: m}
	snap, err := newSettingSnap(bg, []settingDecl{sMax.decl(), sFix.decl()}, src)
	if err != nil {
		t.Fatal(err)
	}
	ctx := withSettings(bg, snap)
	m["t.api.max_page"], m["t.api.fixed"], m["t.api.wait"] = json.RawMessage(`11`), json.RawMessage(`8`), json.RawMessage(`5000`)
	if v, err := sMax.Committed(ctx); v != 11 || err != nil || sMax.Get(ctx) != 9 {
		t.Errorf("live: %d %v (Get %d), want the 11 stored now while the snapshot holds 9", v, err, sMax.Get(ctx))
	}
	if v, err := sFix.Committed(ctx); v != 7 || err != nil {
		t.Errorf("not live: %d %v, want the 7 read at the start", v, err)
	}
	if v, err := sDur.Committed(ctx); v != 2*time.Second || err != nil {
		t.Errorf("not registered: %v %v, want the default", v, err)
	}
	m["t.api.max_page"] = json.RawMessage(`1000`)
	if v, err := sMax.Committed(ctx); v != 50 || err != nil {
		t.Errorf("out of bounds: %d %v, want the default and no error", v, err)
	}
	src.err = errors.New("the database is away")
	if v, err := sMax.Committed(ctx); v != 50 || err == nil {
		t.Errorf("a failed read: %d %v, want the default and the error", v, err)
	}
}

// Of the settings resource, Committed reads the stored row, not the snapshot (which the poll of an hour never refreshes here): in a Hook
// through the Hook's reader, in the transaction of the write; outside one, in a read of its own.
func TestCommittedOfTheSettingsResource(t *testing.T) {
	t.Parallel()
	pollEvery(t, time.Hour)
	a, ts := postgresApp(t, []Interface{Ovr{}, Peek{}}, plugSettings(sMax), plugSettingsResource("ovrs"))
	if c, b := send(t, "POST", ts.URL+"/ovrs", `{"key":"t.api.max_page","value":"9"}`, ""); c != 201 {
		t.Fatalf("set: %d %s", c, b)
	}
	if _, b := send(t, "POST", ts.URL+"/peeks", `{}`, ""); !strings.Contains(b, `"tag":"9"`) {
		t.Errorf("in a Hook: %s, want the stored 9", b)
	}
	ctx := withSettings(context.Background(), a.snap)
	if v, err := sMax.Committed(ctx); v != 9 || err != nil || sMax.Get(ctx) != 50 {
		t.Errorf("outside a Hook: %d %v (Get %d), want the stored 9 while the snapshot holds 50", v, err, sMax.Get(ctx))
	}
	// the Hook reads in the transaction of its write: what an operation of the same batch stored before it is there, and nowhere else yet
	b2, ts := postgresApp(t, []Interface{Ovr{}, Peek{}}, plugSettings(sMax), plugSettingsResource("ovrs"))
	if c, b := send(t, "POST", ts.URL+"/batch", `{"operations":[{"resource":"ovrs","op":"create","body":{"key":"t.api.max_page","value":"8"}},{"resource":"peeks","op":"create","body":{}}]}`, ""); c != 200 || !strings.Contains(b, `"tag":"8"`) {
		t.Errorf("in a Hook of the batch that stores it: %d %s, want the 8 (Get %d)", c, b, sMax.Get(withSettings(context.Background(), b2.snap)))
	}
}

// ---- setting_core ----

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
			Default json.RawMessage                `json:"default"`
			Schema  struct{ Minimum, Maximum int } `json:"schema"`
			Live    bool                           `json:"live"`
		} `json:"x-z0-settings"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil {
		t.Fatal(err)
	}
	d, ok := doc.S["z0.store.list_timeout"]
	if !ok || string(d.Default) != "5000" || d.Schema.Minimum != 100 || d.Schema.Maximum != 60000 || !d.Live {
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
	after(t, a.Close)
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
	after(t, a.Close)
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
			Default    json.RawMessage                `json:"default"`
			Schema     struct{ Minimum, Maximum int } `json:"schema"`
			Live       bool                           `json:"live"`
			HighImpact bool                           `json:"high_impact"`
		} `json:"x-z0-settings"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil {
		t.Fatal(err)
	}
	d, ok := doc.S["z0.policy.path_depth"]
	if !ok || string(d.Default) != "64" || d.Schema.Minimum != 1 || d.Schema.Maximum != 1024 || d.Live {
		t.Errorf("z0.policy.path_depth: %v %+v", ok, d)
	}
}

func TestTheStoresReadThePathDepthOfTheRequest(t *testing.T) {
	t.Parallel()
	a, err := newEnv(pgEnv(t, []Interface{Tuned{}}), []Interface{Tuned{}}, append(allowAllSeed([]Interface{Tuned{}}), plugSettings(sMax), withSource(map[string]string{"z0.policy.path_depth": "3"}))...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	if got := pathDepth.Get(a.carry(t.Context())); got != 3 {
		t.Errorf("K of a request is %d, want the stored 3", got)
	}
	if got := pathDepth.Get(t.Context()); got != model.DefaultPathDepth {
		t.Errorf("with no settings in the context K is %d, want the default", got)
	}
}

// The most items of an each step is a setting of core: Live, 1 to a fixed ceiling of 10000, read from the source of the request; a value
// over the ceiling is ignored (the default is answered), so no source admits a snapshot that is larger.
func TestEachMaxIsASettingOfCore(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Tuned{}}, plugSettings(sMax))
	_, b := send(t, "GET", ts.URL+"/openapi.json", "", "")
	var doc struct {
		S map[string]struct {
			Default json.RawMessage                `json:"default"`
			Schema  struct{ Minimum, Maximum int } `json:"schema"`
			Live    bool                           `json:"live"`
		} `json:"x-z0-settings"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil {
		t.Fatal(err)
	}
	if d, ok := doc.S["z0.flow.each_max"]; !ok || string(d.Default) != "1000" || d.Schema.Minimum != 1 || d.Schema.Maximum != 10000 || !d.Live {
		t.Errorf("z0.flow.each_max: %v %+v", ok, d)
	}
	seed := func(v string) []Option {
		return append(allowAllSeed([]Interface{Tuned{}}), plugSettings(sMax), withSource(map[string]string{"z0.flow.each_max": v}))
	}
	a, err := newEnv(pgEnv(t, []Interface{Tuned{}}), []Interface{Tuned{}}, seed("3")...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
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
	after(t, a.Close)
	if got := pathDepth.Get(a.carry(t.Context())); got != 3 {
		t.Errorf("K of a request of an app with no setting of its own is %d, want the stored 3", got)
	}
}

// ---- setting_hidden_trail ----

// The audit row of a write keeps no value of a field the WRITER's own mask hides on the record: the mask that
// WithSettingsResource puts on a row stamped open whose key is Redacted reaches the announcement the audit trigger reads (z0.write), end to
// end. Here the rule is open to everyone and has no `fields` row, so the table's side names nothing: only the writer's mask can name
// "value", and an engine that drops it (notedOf) announces `hidden:[]` for the Redacted key. That mask is every reader's, so the value is not kept as
// one the writer sent, though they sent it; the value of a key that is none is announced as nothing hidden.
// Law: MaskWrite.others_as_today
func TestTheWritersMaskReachesTheAuditAnnouncement(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	hidden := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a", "b"}, Live: true, Redacted: true}
	open := &Setting[string]{Key: "t.net.port", Default: "a", OneOf: []string{"a", "b"}, Live: true}
	stamped := &Setting[string]{Key: "t.net.stamp", Default: "a", OneOf: []string{"a", "b"}, Live: true}
	schemas := []Interface{HidOvr{}}
	opts := append(allowAllSeed(schemas), plugSettingsResource("hid_ovrs"), plugSettings(hidden, open, stamped))
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, opts...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	exec(t, u, out.String())
	exec(t, u, `CREATE TABLE seen (n serial PRIMARY KEY, k text, v text);
		CREATE FUNCTION see() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO seen (k, v) VALUES (NEW.key, coalesce(current_setting('z0.write', true), '')); RETURN NULL; END $$;
		CREATE TRIGGER see AFTER INSERT ON hid_ovrs FOR EACH ROW EXECUTE FUNCTION see()`)
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := New(schemas, append(opts, WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	for _, key := range []string{"t.net.hosts", "t.net.port"} { // each row stamped open, as an older release of a rolling deploy writes it
		if c, b := send(t, "POST", ts.URL+"/hid_ovrs", `{"key":"`+key+`","value":"\"b\"","redacted":false}`, ""); c != 201 {
			t.Fatalf("create %s: %d %s", key, c, b)
		}
	}
	// A row stamped redacted (the default) keeps no value in the trail either, whatever its key's declaration: the mask of the rule
	// shows it to the writer the rows spare, so only the stamp can name it
	if c, b := send(t, "POST", ts.URL+"/hid_ovrs", `{"key":"t.net.stamp","value":"\"b\""}`, ""); c != 201 {
		t.Fatalf("create the stamped row: %d %s", c, b)
	}
	rows, err := pool.Query(context.Background(), `SELECT k, v FROM seen ORDER BY n`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string][]string{}
	kept := 0
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		var w struct {
			Hidden  []string
			KeepOld []string `json:"keep_old"`
			KeepNew []string `json:"keep_new"`
		}
		if err := json.Unmarshal([]byte(v), &w); err != nil {
			t.Fatalf("the announcement of %s is %q: %v", k, v, err)
		}
		got[k] = w.Hidden
		kept += len(w.KeepOld) + len(w.KeepNew)
	}
	if kept != 0 {
		t.Errorf("%d sides are kept of values that no reader sees", kept)
	}
	if !slices.Equal(got["t.net.hosts"], []string{"value"}) || len(got["t.net.port"]) != 0 || !slices.Equal(got["t.net.stamp"], []string{"value"}) || len(got) != 3 {
		t.Errorf("hidden names announced: %v; want value for the Redacted key and the row stamped redacted, none for the open one", got)
	}
}

// The trail keeps no value of a row that the mask of the overrides hides from every reader, by the same key: base where the resource has one, and a row that
// has none is hidden. With no Redacted setting the stamp alone names it.
// Law: MaskWrite.others_as_today
func TestTheTrailRedactsTheKeysTheMaskHides(t *testing.T) {
	t.Parallel()
	hidden := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a"}, Live: true, Redacted: true}
	open := &Setting[string]{Key: "t.net.port", Default: "a", OneOf: []string{"a"}, Live: true}
	text := func(n string) model.Field { return model.Field{Name: n, Type: model.String} }
	r := model.Resource{Name: "ovr", Plural: "ovrs", Judge: func(context.Context, model.Reader, model.Request) (model.Verdict, error) { return model.Allow(), nil },
		Fields: []model.Field{text("key"), text("value"), {Name: "redacted", Type: model.Bool}}}
	based := r
	based.Fields = append(slices.Clone(r.Fields), text("base"))
	for name, c := range map[string]struct {
		r     model.Resource
		decls []AnySetting
		rec   model.Record
		want  bool
	}{
		"a Redacted key":               {r, []AnySetting{hidden, open}, model.Record{"key": "t.net.hosts"}, true},
		"an open key":                  {r, []AnySetting{hidden, open}, model.Record{"key": "t.net.port"}, false},
		"an open key stamped redacted": {r, []AnySetting{hidden, open}, model.Record{"key": "t.net.port", "redacted": true}, true},
		"no key":                       {r, []AnySetting{hidden, open}, model.Record{}, true},
		"a Redacted key by its base":   {based, []AnySetting{hidden, open}, model.Record{"key": "t.net.hosts@eu", "base": "t.net.hosts"}, true},
		"no base":                      {based, []AnySetting{hidden, open}, model.Record{"key": "t.net.port"}, true},
		"no Redacted setting, no key":  {r, []AnySetting{open}, model.Record{}, false},
		"no Redacted setting, stamped": {r, []AnySetting{open}, model.Record{"redacted": true}, true},
	} {
		got := config{settingsRes: "ovr", settings: c.decls}.hideStale([]model.Resource{c.r})[0].Redacts(c.rec)
		if (len(got) == 1 && got[0] == "value") != c.want || len(got) > 1 {
			t.Errorf("%s: %v, want value %v", name, got, c.want)
		}
	}
}

// ---- setting_pin ----

// Z0_SETTINGS pins a value for the life of the process: read as pinned (Get, Committed, the document), refused as a write (CheckSetting;
// the Hook of contrib/settings has its own test), never stored, and released by the next start that does not carry it. A bad key or a bad
// value refuses the start with exit 2.
func TestThePinHoldsAndLetsGo(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Tuned{}}
	stored := withSource(map[string]string{"t.api.max_page": "7", "t.api.mode": `"b"`})
	a, ts := postgresAppEnv(t, envOf("Z0_SETTINGS", `{"t.api.max_page": 3}`), schemas, plugSettings(sMax, sTag), stored)
	ctx := a.carry(t.Context())
	if got := sMax.Get(ctx); got != 3 {
		t.Errorf("Get of a pinned key answers %d, want the pin 3 over the stored 7", got)
	}
	if got, err := sMax.Committed(ctx); got != 3 || err != nil {
		t.Errorf("Committed of a pinned key answers %d, %v, want the pin 3", got, err)
	}
	if got := sTag.Get(ctx); got != "b" {
		t.Errorf("a key that is not pinned answers %q, want the stored b", got)
	}
	if c, b := send(t, "POST", ts.URL+"/tuneds", `{}`, ""); c != 201 || !strings.Contains(b, `"tag":"3"`) {
		t.Errorf("a request reads the pin: %d %s", c, b)
	}
	_, b := send(t, "GET", ts.URL+"/openapi.json", "", "")
	var doc struct {
		S map[string]map[string]any `json:"x-z0-settings"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil || doc.S["t.api.max_page"]["pinned"] != true {
		t.Errorf("the document does not mark the pin: %v %v", err, doc.S["t.api.max_page"])
	}
	if _, has := doc.S["t.api.mode"]["pinned"]; has {
		t.Error("the document marks a key that is not pinned")
	}
	if strings.Contains(b, `"pinned":3`) {
		t.Error("the document holds the pinned value")
	}
	for _, key := range []string{"t.api.max_page", "t.api.max_page@tenant"} {
		if err := CheckSetting(ctx, key, json.RawMessage("7")); err == nil || !strings.Contains(err.Error(), "pinned") {
			t.Errorf("CheckSetting of %s: %v, want a refusal that says pinned", key, err)
		}
	}
	if err := CheckSetting(ctx, "t.api.mode", json.RawMessage(`"a"`)); err != nil {
		t.Errorf("CheckSetting of a key that is not pinned: %v", err)
	}
	if info, ok := LookupSetting(ctx, "t.api.max_page@tenant"); !ok || !info.Pinned {
		t.Errorf("LookupSetting: %+v %v, want Pinned", info, ok)
	}
	if info, _ := LookupSetting(ctx, "t.api.mode"); info.Pinned {
		t.Error("LookupSetting marks a key that is not pinned")
	}

	// the next start, without the pin, lets it go: nothing was stored
	b2, _ := postgresAppEnv(t, envOf(), schemas, plugSettings(sMax, sTag), stored)
	ctx = b2.carry(t.Context())
	if got := sMax.Get(ctx); got != 7 {
		t.Errorf("after the pin is gone Get answers %d, want the stored 7", got)
	}
	if err := CheckSetting(ctx, "t.api.max_page", json.RawMessage("7")); err != nil {
		t.Errorf("after the pin is gone CheckSetting: %v", err)
	}
}

func TestABadPinRefusesTheStart(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Tuned{}}
	for name, tc := range map[string]struct{ env, want string }{
		"a key nobody declares":     {`{"t.api.nope": 1}`, "is no setting"},
		"a qualified key":           {`{"t.api.max_page@a": 5}`, "is no setting"},
		"a value over Max":          {`{"t.api.max_page": 101}`, "at most 100"},
		"a value of the wrong type": {`{"t.api.max_page": "x"}`, "an integer"},
		"a null":                    {`{"t.api.max_page": null}`, "must not be null"},
		"a value outside OneOf":     {`{"t.api.mode": "c"}`, "one of"},
		"not an object":             {`[1]`, "Z0_SETTINGS"},
		"not JSON":                  {`{`, "Z0_SETTINGS"},
	} {
		opts := append(allowAllSeed(schemas), plugSettings(sMax, sTag))
		a, err := newEnv(envOf("Z0_SETTINGS", tc.env), schemas, append([]Option{pgStore(t, schemas, opts...)}, opts...)...)
		if err == nil {
			a.Close()
		}
		if err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	var o, e syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	code := run(ctx, []string{"serve"}, pgEnv(t, schemas, "Z0_SETTINGS", `{"t.api.max_page": 0}`), strings.NewReader(""), &o, &e, schemas, append(allowAllSeed(schemas), plugSettings(sMax))...)
	if code != 2 || !strings.Contains(e.String(), "at least 1") {
		t.Errorf("serve: exit %d: %s", code, e.String())
	}
}

// ---- setting_resource ----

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
	after(t, pool.Close)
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

// At New, core marks an active row whose value the declaration of its key now refuses (a release narrowed the bounds, or no longer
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
	after(t, pool.Close)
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

// Committed reads the rows Get reads. In a rolling deploy a narrower release that starts later stamps the row out_of_bounds;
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
	after(t, pool.Close)
	release := func(s AnySetting) (*App, *httptest.Server) {
		a, err := New(schemas, append(allowTables(schemas...), WithPool(pool), plugSettingsResource("bnd_ovrs"), plugSettings(s))...)
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(a)
		t.Cleanup(func() { ts.Close(); a.Close() })
		return a, ts
	}
	a, wide := release(bndLimit)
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
	if v, err := bndLimit.Committed(withSettings(t.Context(), a.snap)); v != 50 || err != nil {
		t.Errorf("Committed outside a Hook of the wide release: %d %v, want the stored 50", v, err)
	}
	if m, err := a.snap.src.load(t.Context()); string(m[bndLimit.Key]) != "50" || err != nil { // what each poll of the wide release reads
		t.Errorf("the poll of the wide release reads %s %v, want the stored 50", m[bndLimit.Key], err)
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

// ---- setting_wire ----

// A Tuned is a resource whose hook reads a setting: the tag of a create is what Get answers in the context of the request.
type Tuned struct{ Schema }

func (Tuned) Fields() []Field { return []Field{String("tag").MaxLen(50).Optional()} }
func (Tuned) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			rec["tag"] = fmt.Sprint(sMax.Get(ctx))
		}
		return nil
	}
}

// withSource gives the app a fake source of stored values.
func withSource(m map[string]string) Option {
	raw := map[string]json.RawMessage{}
	for k, v := range m {
		raw[k] = json.RawMessage(v)
	}
	return func(c *config) { c.settingSrc = fakeSource{m: raw} }
}

func TestARequestAndAHandlerReadTheSnapshotOfTheApp(t *testing.T) {
	t.Parallel()
	got := make(chan int, 1)
	h := withHandler(th("hs", func(ctx context.Context, _ http.Handler, _ Event) error {
		select {
		case got <- sMax.Get(ctx):
		default:
		}
		return nil
	}))

	_, ts := postgresApp(t, []Interface{Tuned{}}, plugSettings(sMax), withSource(map[string]string{"t.api.max_page": "7"}), h, quick)
	c, b := send(t, "POST", ts.URL+"/tuneds", `{}`, "")
	if c != 201 || !strings.Contains(b, `"tag":"7"`) {
		t.Fatalf("a request does not read the stored value: %d %s", c, b)
	}
	if v := <-got; v != 7 {
		t.Fatalf("a handler read %d, want 7", v)
	}
}

//testhygiene:serial slog.SetDefault: it reads the process log
func TestWithoutSettingsAnAppAnswersTheDefaults(t *testing.T) {
	b := logs(t)
	_, ts := postgresApp(t, []Interface{Tuned{}})
	if c, b := send(t, "POST", ts.URL+"/tuneds", `{}`, ""); c != 201 || !strings.Contains(b, `"tag":"50"`) {
		t.Fatalf("%d %s", c, b)
	}
	var doc struct {
		S map[string]any `json:"x-z0-settings"`
	}
	if _, b := send(t, "GET", ts.URL+"/openapi.json", "", ""); json.Unmarshal([]byte(b), &doc) != nil || len(doc.S) != 10 || doc.S["z0.mcp.http_enabled"] == nil || doc.S["z0.mcp.log_enabled"] == nil || doc.S["z0.policy.path_depth"] == nil || doc.S["z0.store.list_timeout"] == nil || doc.S["z0.flow.wait_timeout"] == nil || doc.S["z0.flow.wait_poll"] == nil || doc.S["z0.flow.each_max"] == nil || doc.S["z0.data.erase_set_max"] == nil {
		t.Fatalf("an app with no setting of its own lists %v, want the ten of core", doc.S)
	}
	if !strings.Contains(b.String(), "not registered") { // core's are, so the app has a snapshot, which names a setting read but never registered
		t.Fatalf("a setting read and not registered is not logged: %s", b)
	}
}

func TestOpenAPIListsTheSettings(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Tuned{}}, plugSettings(sMax, sDur, sOn, &Setting[string]{Key: "t.api.mode", Default: "a", OneOf: []string{"a", "b"}, Live: true, Doc: "Which"}))
	_, b := send(t, "GET", ts.URL+"/openapi.json", "", "")
	var doc struct {
		S map[string]map[string]any `json:"x-z0-settings"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil || len(doc.S) != 14 { // the four and the ten of core
		t.Fatalf("%v %v", err, doc.S)
	}
	// every member there is, and no scope: who may write a key is a row of the policy
	for key, want := range map[string]string{
		"t.api.max_page": `{"schema":{"type":"integer","minimum":1,"maximum":100},"default":50,"live":true,"redacted":false,"description":""}`,
		"t.api.wait":     `{"schema":{"type":"integer","minimum":1000,"maximum":60000,"x-z0-unit":"ms"},"default":2000,"live":true,"redacted":false,"description":""}`,
		"t.api.on":       `{"schema":{"type":"boolean"},"default":true,"live":true,"redacted":false,"description":""}`,
		"t.api.mode":     `{"schema":{"type":"string","enum":["a","b"]},"default":"a","live":true,"redacted":false,"description":"Which"}`,
	} {
		var w map[string]any
		if err := json.Unmarshal([]byte(want), &w); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(doc.S[key], w) {
			t.Errorf("%s: %v, want %v", key, doc.S[key], w)
		}
	}
}

// The document lists declarations, never a value of the environment, whoever asks; a redacted setting shows no default either.
func TestTheDocumentHoldsNoValueOfTheEnvironmentAndNoDefaultOfARedactedSetting(t *testing.T) {
	t.Parallel()
	hosts := &Setting[string]{Key: "t.http.allowed_hosts", Default: "internal.example", OneOf: []string{"internal.example", "b"}, Redacted: true}
	port := &Setting[int]{Key: "t.http.port", Default: 7431, Min: 7000, Max: 7999, Redacted: true}
	flag := &Setting[bool]{Key: "t.http.strict", Default: true, Redacted: true}
	_, ts := postgresApp(t, []Interface{Tuned{}}, plugSettings(hosts, port, flag, sMax))
	_, b := send(t, "GET", ts.URL+"/openapi.json", "", "")
	for _, w := range []string{"internal.example", "7431", "7000", "7999", "z0.http", "z0.db", "database_url", "read_only"} {
		if strings.Contains(b, w) {
			t.Errorf("the document holds %q", w)
		}
	}
	var doc struct {
		S map[string]map[string]any `json:"x-z0-settings"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil || doc.S["t.http.allowed_hosts"]["redacted"] != true {
		t.Fatalf("%v %v", err, doc.S)
	}
	for _, key := range []string{"t.http.allowed_hosts", "t.http.port", "t.http.strict"} {
		if _, has := doc.S[key]["default"]; has || doc.S[key]["redacted"] != true {
			t.Errorf("the redacted setting %s lists its default: %v", key, doc.S[key])
		}
	}
	if _, has := doc.S["t.api.max_page"]["default"]; !has {
		t.Error("a plain setting lost its default")
	}
}

// The mcp command over stdio reaches the API with the snapshot of the app too.
func TestTheStdioSurfaceReadsTheSnapshotOfTheApp(t *testing.T) {
	t.Parallel()
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"run","arguments":{"href":"/tuneds","control":"create","input":{}}}}` + "\n"
	var o, e syncBuffer
	pr, pw := io.Pipe()
	done := make(chan int, 1)
	go func() {
		done <- run(t.Context(), []string{"mcp"}, pgEnv(t, []Interface{Tuned{}}), pr, &o, &e, []Interface{Tuned{}}, append(allowAllSeed([]Interface{Tuned{}}), plugSettings(sMax), withSource(map[string]string{"t.api.max_page": "7"}))...)
	}()
	go func() { _, _ = io.WriteString(pw, in) }()
	for deadline := time.Now().Add(pgtest.Patience); strings.Count(o.String(), "\n") < 2 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
	}
	_ = pw.Close()
	if code := <-done; code != 0 || !strings.Contains(o.String(), `tag\":\"7\"`) {
		t.Fatalf("exit %d: %s %s", code, o.String(), e.String())
	}
}

// A Bundle's hook writes a Tuned through the Writer: the hook of the inner write must see the snapshot of the app.
type Bundle struct{ Schema }

func (Bundle) Fields() []Field { return []Field{String("note").MaxLen(50).Optional()} }
func (Bundle) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		_, err := WriterFrom(ctx).Create("tuned", map[string]any{})
		return err
	}
}

func TestAnInnerWriteOfAWriterReadsTheSnapshotOfTheApp(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Bundle{}, Tuned{}}, plugSettings(sMax), withSource(map[string]string{"t.api.max_page": "7"}))
	if c, b := send(t, "POST", ts.URL+"/bundles", `{}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	if c, b := send(t, "GET", ts.URL+"/tuneds", "", ""); c != 200 || !strings.Contains(b, `"tag":"7"`) {
		t.Fatalf("%d %s", c, b)
	}
}

func TestABatchReadsTheSnapshotOfTheApp(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Tuned{}}, plugSettings(sMax), withSource(map[string]string{"t.api.max_page": "7"}))
	if c, b := send(t, "POST", ts.URL+"/batch", `{"operations":[{"resource":"tuneds","op":"create","body":{}}]}`, ""); c != 200 || !strings.Contains(b, `"tag":"7"`) {
		t.Fatalf("%d %s", c, b)
	}
}

// A WithMiddleware function and a WithPublic handler run app code: they read the stored value, as the API does.
func TestAMiddlewareAndAPublicHandlerReadTheSnapshotOfTheApp(t *testing.T) {
	t.Parallel()
	mw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Max", fmt.Sprint(sMax.Get(r.Context())))
			next.ServeHTTP(w, r)
		})
	})
	pub := plugPublic(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, sMax.Get(r.Context()))
	}), "/pub")
	_, ts := postgresApp(t, []Interface{Tuned{}}, plugSettings(sMax), withSource(map[string]string{"t.api.max_page": "7"}), mw, pub)
	resp, err := http.Get(ts.URL + "/tuneds")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("X-Max"); got != "7" {
		t.Errorf("the middleware read %q, want 7", got)
	}
	if c, b := send(t, "GET", ts.URL+"/pub", "", ""); c != 200 || b != "7" {
		t.Errorf("the public handler read %d %q, want 7", c, b)
	}
}

// MCP over HTTP reaches the API with the snapshot of the app.
func TestMCPOverHTTPReadsTheSnapshotOfTheApp(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Tuned{}}, plugSettings(sMax), withSource(map[string]string{"t.api.max_page": "7"}))
	text, isErr := tool(t, mcpSession(t, ts.URL+"/mcp"), "run", map[string]any{"href": "/tuneds", "control": "create", "input": map[string]any{}})
	if isErr || !strings.Contains(text, `"tag":"7"`) {
		t.Fatalf("%v %s", isErr, text)
	}
}
