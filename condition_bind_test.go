// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A GrantOrder is read by a manager of its region: a row of grantRows for each manager reads the region of the record, as data.
type GrantOrder struct{ Schema }

func (GrantOrder) Fields() []Field {
	return []Field{String("region").MaxLen(10).Filter(), Decimal("amount", 10, 2).Optional()}
}

// grantRows: the admin does anything; a manager gets and lists the orders of the one region it manages, and creates nothing.
const grantRows = `[{"key":"admin","when":{"field":"$actor.id","eq":"admin"},"then":{"effect":"allow"}},` +
	`{"key":"mgr-x","when":{"all":[{"field":"$actor.id","eq":"mgr-x"},{"field":"$request.action","in":["get","list"]},{"field":"region","eq":"x"}]},"then":{"effect":"allow"}},` +
	`{"key":"mgr-y","when":{"all":[{"field":"$actor.id","eq":"mgr-y"},{"field":"$request.action","in":["get","list"]},{"field":"region","eq":"y"}]},"then":{"effect":"allow"}}]`

// The row of a manager of region x lists, reads and refuses by the scope the compiler makes of it: only region x's orders come back, a
// region y order is not found. The stores agree on any such filter (the BoundCondition store suite).
func TestGrantConditionScopesTheOrdersOfARegion(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{GrantOrder{}}, append(allowAllSeed([]Interface{GrantOrder{}}), WithMiddleware(stampUser(&trail{}, "auth")))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	do := func(user, method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User", user)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	ids := map[string]string{}
	for _, r := range []string{"x", "y", "x"} {
		c, b := do("admin", "POST", "/grant_orders", `{"region":"`+r+`"}`)
		if c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		ids[r+string(rune('0'+len(ids)))] = idOf(t, b)
	}
	_, list := do("mgr-x", "GET", "/grant_orders", "")
	if n := strings.Count(list, `"region":"x"`); n != 2 || strings.Contains(list, `"region":"y"`) {
		t.Errorf("a manager of x lists %d orders of x and some of y: %s", n, list)
	}
	for k, id := range ids {
		want := 404
		if strings.HasPrefix(k, "x") {
			want = 200
		}
		if c, _ := do("mgr-x", "GET", "/grant_orders/"+id, ""); c != want {
			t.Errorf("a manager of x reads the order %s: %d, want %d", k, c, want)
		}
	}
}
