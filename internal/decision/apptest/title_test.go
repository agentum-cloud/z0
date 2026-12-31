// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"net/http"
	"strings"
	"testing"
)

// The title of a row goes to a person wherever its key does, and to nobody else: the 403 and what it says of the row nearest, a batch, the answer of /mcp and
// the answer of evaluate.
func TestTheTitleOfARowStandsBesideItsKey(t *testing.T) {
	t.Parallel()
	const refuses, near = "Hóa đơn trên 1000 cần hai người", "Bán khi còn hàng"
	rows := strings.Replace(strings.Replace(saleRows, `{"key":"no-big",`, `{"key":"no-big","title":"`+refuses+`",`, 1), `{"key":"sell",`, `{"key":"sell","title":"`+near+`",`, 1)
	w := newNearOf(t, saleInputs, rows)

	const big = `{"qty":1,"price":2000,"note":"x"}`
	status, p, body := w.problemOf("ann", "/sales", big)
	if status != http.StatusForbidden || p["row"] != "no-big" || p["row_title"] != refuses || p["title"] != "Forbidden" {
		t.Errorf("a deny row: %d %s", status, body)
	}
	if status, p, body = w.problemOf("ann", "/batch", `{"operations":[{"resource":"sales","op":"create","body":`+big+`}]}`); status != http.StatusForbidden || p["row_title"] != refuses {
		t.Errorf("a batch: %d %s", status, body)
	}
	if out := mcpCall(t, w.url, "ann", "run", `{"href":"","control":"batch","input":{"dry_run":true,"operations":[{"resource":"sales","op":"create","body":`+big+`}]}}`); !strings.Contains(out, `\"row_title\":\"`+refuses+`\"`) {
		t.Errorf("/mcp: %s", out)
	}

	status, p, body = w.problemOf("ann", "/sales", saleBody)
	if n, _ := p["near"].(map[string]any); status != http.StatusForbidden || p["row"] != "default" || p["row_title"] != nil || n["row"] != "sell" || n["row_title"] != near {
		t.Errorf("the default and the row nearest: %d %s", status, body)
	}
	// who may not read the version is told of no row but the one of the refusal, as before
	if _, _, body = w.problemOf("cal", "/sales", saleBody); strings.Contains(body, "row_title") {
		t.Errorf("cal is told a title with no key: %s", body)
	}
	if status, _, body = w.problemOf("", "/sales", big); status != http.StatusUnauthorized || strings.Contains(body, "row_title") {
		t.Errorf("a visitor: %d %s", status, body)
	}
}

func TestEvaluateNamesTheTitleOfItsRow(t *testing.T) {
	t.Parallel()
	const title = "Trên 100 cần hỏi"
	a := newJudged(t)
	a.engineTables(permTable("", row("all", "allow", actionIn(versionActions))))
	var d string
	a.opened(func() { d = a.decision("refunds-title", "refund") })
	v := a.put(d, "a title", permTable("", strings.Replace(row("over", "deny", `{"field":"amount","gt":100}`), `{"key":"over",`, `{"key":"over","title":"`+title+`",`, 1)+","+row("all", "allow", `{"field":"$request.kind","ne":"service"}`)))
	ask := func(status int, record string) map[string]any {
		t.Helper()
		got, m := a.evaluated("ann", d, `{"version_id":"`+v+`","action":"delete","record":`+record+`}`)
		if got != status {
			t.Fatalf("%s: %d %v, want %d", record, got, m, status)
		}
		return m
	}
	if got := ask(200, `{"amount":200}`); got["effect"] != "deny" || got["row"] != "over" || got["row_title"] != title {
		t.Errorf("the row that decides: %v", got)
	}
	if got := ask(200, `{"amount":50}`); got["row"] != "all" || got["row_title"] != nil {
		t.Errorf("a row with no title: %v", got)
	}
	if got := ask(422, `{"amount":null}`); got["row"] != "over" || got["row_title"] != title {
		t.Errorf("a row that cannot be computed: %v", got)
	}
}
