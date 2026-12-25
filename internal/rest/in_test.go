// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

var (
	team   = model.Resource{Name: "team", Plural: "teams", Fields: []model.Field{{Name: "name", Type: model.String}}}
	member = model.Resource{Name: "member", Plural: "members", Fields: []model.Field{
		{Name: "name", Type: model.String, MaxLength: 20},
		{Name: "team_id", Type: model.Ref, Target: "team", Filter: true},
		{Name: "status", Type: model.String, Enum: []string{"new", "paid", "void"}, Filter: true},
		{Name: "nick", Type: model.String, MaxLength: 20, Optional: true, Filter: true},
	}}
	teamSet = []model.Resource{team, member}
)

// inFixture is a server with three teams and seven members, the first two teams holding all of them.
func inFixture(t *testing.T) (h http.Handler, teams []string) {
	t.Helper()
	h, err := Handler(teamSet, testdb.NewStore(t, teamSet...))
	if err != nil {
		t.Fatal(err)
	}
	h = versioned(h)
	for i := 0; i < 3; i++ {
		w := do(h, "POST", "/teams", fmt.Sprintf(`{"name":"t%d"}`, i))
		var rec model.Record
		if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil || w.Code != 201 {
			t.Fatalf("create team: %d %s", w.Code, w.Body)
		}
		teams = append(teams, rec["id"].(string))
	}
	for i := 0; i < 7; i++ {
		status := []string{"new", "paid", "void"}[i%3]
		body := fmt.Sprintf(`{"name":"m%d","team_id":%q,"status":%q}`, i, teams[i%2], status)
		if w := do(h, "POST", "/members", body); w.Code != 201 {
			t.Fatalf("create member: %d %s", w.Code, w.Body)
		}
	}
	return h, teams
}

func listOf(t *testing.T, h http.Handler, path string) page {
	t.Helper()
	w := do(h, "GET", path, "")
	var p page
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != 200 {
		t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
	}
	return p
}

func TestInFiltersAList(t *testing.T) {
	t.Parallel()
	h, teams := inFixture(t)
	two := teams[0] + "," + teams[1]
	if got := len(listOf(t, h, "/teams?id_in="+two).Items); got != 2 {
		t.Errorf("id_in of two teams: %d teams", got)
	}
	if got := len(listOf(t, h, "/teams?id_in="+strings.ToUpper(teams[2])+","+teams[2]).Items); got != 1 {
		t.Errorf("id_in with a repeated id (once in capitals): %d teams", got)
	}
	if got := names(listOf(t, h, "/members?team_id_in="+teams[1])); got != "m1 m3 m5" {
		t.Errorf("team_id_in of one team: %q", got)
	}
	if got := len(listOf(t, h, "/members?team_id_in="+two).Items); got != 7 {
		t.Errorf("team_id_in of two teams: %d members", got)
	}
	if got := names(listOf(t, h, "/members?status_in=new,paid&team_id_in="+teams[0])); got != "m0 m4 m6" {
		t.Errorf("status_in and team_id_in: %q", got)
	}
	// a deleted record is listed only when asked for (team 2 has no members, so it can go)
	two = teams[0] + "," + teams[2]
	if w := do(h, "DELETE", "/teams/"+teams[2], ""); w.Code != 204 && w.Code != 200 {
		t.Fatalf("delete team: %d %s", w.Code, w.Body)
	}
	if got := len(listOf(t, h, "/teams?id_in="+two).Items); got != 1 {
		t.Errorf("id_in with a deleted team: %d teams", got)
	}
	if got := len(listOf(t, h, "/teams?include_deleted=true&id_in="+two).Items); got != 2 {
		t.Errorf("id_in with a deleted team and include_deleted: %d teams", got)
	}
}

func TestInPagesWithSortAndLimit(t *testing.T) {
	t.Parallel()
	h, teams := inFixture(t)
	q := "team_id_in=" + teams[0] + "," + teams[1] + "&limit=3"
	for _, sort := range []string{"", "&sort=-created_at"} {
		var all []string
		p := listOf(t, h, "/members?"+q+sort)
		for pages := 0; ; pages++ {
			all = append(all, strings.Fields(names(p))...)
			if p.Next == "" {
				break
			}
			if pages > 3 {
				t.Fatal("too many pages")
			}
			p = listOf(t, h, "/members?"+q+sort+"&cursor="+p.Next)
		}
		if len(all) != 7 {
			t.Errorf("pages of 3 with %q: %v", sort, all)
		}
	}
}

func TestACursorIsBoundToTheValuesOfIn(t *testing.T) {
	t.Parallel()
	h, teams := inFixture(t)
	p := listOf(t, h, "/members?limit=2&team_id_in="+teams[0]+","+teams[1])
	if p.Next == "" {
		t.Fatal("no next page")
	}
	for what, query := range map[string]string{
		"other values":   "team_id_in=" + teams[0] + "," + teams[2],
		"another order":  "team_id_in=" + teams[1] + "," + teams[0],
		"no filter":      "limit=2",
		"another filter": "team_id_in=" + teams[0] + "," + teams[1] + "&status=new",
	} {
		w := do(h, "GET", "/members?"+query+"&cursor="+p.Next, "")
		if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_query") {
			t.Errorf("a cursor with %s: %d %s", what, w.Code, w.Body)
		}
	}
	if w := do(h, "GET", "/members?limit=2&team_id_in="+teams[0]+","+teams[1]+"&cursor="+p.Next, ""); w.Code != 200 {
		t.Errorf("a cursor with its own filters: %d %s", w.Code, w.Body)
	}
}

func TestInRefusesWhatIsNoList(t *testing.T) {
	t.Parallel()
	h, teams := inFixture(t)
	many := func(n int) string {
		vs := make([]string, n)
		for i := range vs {
			vs[i] = teams[0]
		}
		return strings.Join(vs, ",")
	}
	for query, want := range map[string]string{
		"/members?team_id_in=" + many(201):                   "at most 200",
		"/members?team_id_in=":                               "is empty",
		"/members?team_id_in=" + teams[0] + ",":              "value 2",
		"/members?team_id_in=" + teams[0] + ",x," + teams[1]: "value 2",
		"/teams?id_in=not-a-uuid":                            "value 1",
		"/members?status_in=new,bogus":                       "value 2",
		"/members?nick_in=a":                                 "unknown query parameter",
		"/members?name_in=a":                                 "unknown query parameter",
		"/members?id_in=" + teams[0] + "&id_in=" + teams[1]:  "given 2 times",
	} {
		w := do(h, "GET", query, "")
		if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_query") || !strings.Contains(w.Body.String(), want) {
			t.Errorf("GET %.60s: %d %s, want 400 with %q", query, w.Code, w.Body, want)
		}
	}
	if w := do(h, "GET", "/members?team_id_in="+many(200), ""); w.Code != 200 {
		t.Errorf("200 values: %d %s", w.Code, w.Body)
	}
}
