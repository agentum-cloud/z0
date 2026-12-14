// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// cloudEvent is e as json.Marshal writes it, decoded.
func cloudEvent(t *testing.T, e Event) map[string]any {
	t.Helper()
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestAnEventIsACloudEvent: every member of the JSON format of CloudEvents 1.0, the empty ones of data left out and Attempt never in.
func TestAnEventIsACloudEvent(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 4, 9, 30, 0, 5000, time.FixedZone("", 7*3600))
	full := Event{ID: "i", Resource: "refund_request", RecordID: "r", Op: OpPatch, Version: 2, Actor: "ann", At: at,
		Action: "approve", RequestID: "q", InternalBy: "h", Kind: "agent", Via: "bot", Tags: []string{"b", "a", "b"}, Attempt: 3}
	want := map[string]any{"specversion": "1.0", "id": "i", "source": "/refund_request", "type": "refund_request.approve",
		"subject": "r", "time": "2026-12-04T02:30:00.000005Z", "data": map[string]any{"version": 2.0, "actor": "ann",
			"action": "approve", "request_id": "q", "internal_by": "h", "kind": "agent", "via": "bot", "tags": []any{"b", "a", "b"}}}
	if got := cloudEvent(t, full); !reflect.DeepEqual(got, want) {
		t.Errorf("a move: %v", got)
	}
	bare := Event{ID: "i", Resource: "refund_request", RecordID: "r", Op: OpCreate, Version: 1, At: at.UTC()}
	want = map[string]any{"specversion": "1.0", "id": "i", "source": "/refund_request", "type": "refund_request.create",
		"subject": "r", "time": "2026-12-04T02:30:00.000005Z", "data": map[string]any{"version": 1.0}}
	if got := cloudEvent(t, bare); !reflect.DeepEqual(got, want) || bare.Type() != "refund_request.create" {
		t.Errorf("a create: %v %q", got, bare.Type())
	}
	// The default decoder would match "id" to ID and fill nothing else, with no error.
	var back Event
	if err := json.Unmarshal([]byte(`{"specversion":"1.0","id":"i"}`), &back); err == nil || back.ID != "" {
		t.Errorf("read back: %q %v", back.ID, err)
	}
}

// TestADeliveredCreateAndMoveAreCloudEvents: the events a handler gets for a create and a move, on PostgreSQL.
func TestADeliveredCreateAndMoveAreCloudEvents(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		_, ts := mk(t, []Interface{Purchase{}}, withHandler(th("h1", s.handle)), quick)
		c, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
		var o struct{ ID string }
		if err := json.Unmarshal([]byte(b), &o); err != nil || c != 201 {
			t.Fatalf("create: %d %s %v", c, b, err)
		}
		if c, _, b := hdo(t, "POST", ts.URL+"/purchases/"+o.ID+"/pay", "", "If-Match", `"1"`); c != 200 {
			t.Fatalf("pay: %d %s", c, b)
		}
		got := map[string]map[string]any{}
		for _, e := range waitEvents(t, s, 2) {
			m := cloudEvent(t, e)
			typ, _ := m["type"].(string)
			if typ != e.Type() || m["specversion"] != "1.0" || m["id"] != e.ID || m["source"] != "/purchase" || m["subject"] != o.ID || m["time"] == nil {
				t.Errorf("the event: %v", m)
			}
			got[typ], _ = m["data"].(map[string]any)
		}
		create, pay := got["purchase.create"], got["purchase.pay"]
		if create["version"] != 1.0 || create["action"] != nil || create["request_id"] == nil || pay["version"] != 2.0 || pay["action"] != "pay" {
			t.Errorf("the data: %v", got)
		}
	})
}

// TestAnEventCarriesTheKindAndViaOfItsWriter: the kind and the Via of the actor of a write are in its event and its CloudEvent data, as they are
// kept in the outbox row and read back.
func TestAnEventCarriesTheKindAndViaOfItsWriter(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		a, _ := mk(t, []Interface{Purchase{}}, withHandler(th("h1", s.handle)), quick)
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: "ann", Kind: KindAgent, Via: "bot"})))
		}))
		t.Cleanup(ts.Close)
		if c, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		e := waitEvents(t, s, 1)[0]
		data, _ := cloudEvent(t, e)["data"].(map[string]any)
		if e.Kind != KindAgent || e.Via != "bot" || data["kind"] != "agent" || data["via"] != "bot" {
			t.Errorf("the event: %+v, its data %v", e, data)
		}
	})
}
