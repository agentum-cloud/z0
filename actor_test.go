// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// An actor id with a NUL byte or invalid UTF-8 is refused before any rule or statement, with the same answer on every store; one
// that is valid text, a quote, a backslash or a letter outside ASCII included, is kept as it is.
func TestAnActorThatIsNotTextIsRefusedOnEveryStore(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), applied(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for name, opt := range map[string]Option{"memory": InMemory(), "postgres": WithPool(pool)} {
		t.Run(name, func(t *testing.T) {
			a, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opt)...)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			for _, bad := range []string{"a\x00b", "\xff", "ok\xc3"} {
				for _, rq := range [][3]string{{"POST", "/orders", `{"number":"A1"}`}, {"GET", "/orders", ""}, {"GET", "/", ""}} {
					if c, b := asUser(a, bad, rq[0], rq[1], rq[2]); c != 400 || !strings.Contains(b, "invalid_header") {
						t.Errorf("%q %s %s: %d %s", bad, rq[0], rq[1], c, b)
					}
				}
			}
			for i, id := range []string{"o'brien", `back\slash`, "Nguyễn Văn", ""} {
				c, b := asUser(a, id, "POST", "/orders", fmt.Sprintf(`{"number":"B%d"}`, i))
				if want, _ := json.Marshal(id); c != 201 || (id != "" && !strings.Contains(b, `"created_by":`+string(want))) {
					t.Errorf("%q: %d %s", id, c, b)
				}
			}
		})
	}
}
