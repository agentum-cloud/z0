// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Peek is a resource whose Hook writes Committed of sMax into tag on a create.
type Peek struct{ Schema }

func (Peek) Fields() []Field { return []Field{String("tag").MaxLen(50).Optional()} }
func (Peek) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}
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
	old := settingsPoll
	settingsPoll = time.Hour
	defer func() { settingsPoll = old }()
	a, ts := memoryApp(t, []Interface{Ovr{}, Peek{}}, WithSettings(sMax), WithSettingsResource("ovrs"))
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
}
