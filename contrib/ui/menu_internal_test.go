// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
)

// logged keeps what is logged: a record is its level, its message and its attributes as text.
type logged struct {
	mu   sync.Mutex
	rows []string
	lvls []slog.Level
}

func (l *logged) Enabled(context.Context, slog.Level) bool { return true }
func (l *logged) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *logged) WithGroup(string) slog.Handler            { return l }
func (l *logged) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool { fmt.Fprintf(&b, " %s=%v", a.Key, a.Value); return true })
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rows, l.lvls = append(l.rows, b.String()), append(l.lvls, r.Level)
	return nil
}

// A question that fails for a reason other than a refusal (the database is down, the context is cancelled) leaves the entry out, as a refusal
// does, and says so once in the log: the name of the resource, never the person and never the text of the error.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAMenuQuestionThatFailsIsLoggedAndOnlyThen(t *testing.T) {
	entries := []menuEntry{
		{resource: "order", link: linkConfig{Path: "/orders", Label: "Orders"}},
		{resource: "ui_theme", system: true, link: linkConfig{Path: "/ui_themes", Label: "Themes"}},
	}
	record := &logged{}
	before := slog.Default()
	slog.SetDefault(slog.New(record))
	t.Cleanup(func() { slog.SetDefault(before) })

	asked := map[string]int{}
	ask := func(_ context.Context, req z0.Request, _ z0.Principal) error {
		asked[req.Resource]++
		if req.Resource == "ui_theme" {
			return errors.New("dial tcp 10.0.0.7:5432: connection refused, password=hunter2")
		}
		return fmt.Errorf("the rules say no: %w", z0.ErrForbidden)
	}
	if menus := menusOf(shownTo(entries, mayOf(answersOf(t.Context(), z0.Principal{Actor: "alice@example.com"}, ask)), nil)); len(menus) != 0 {
		t.Errorf("the menu is %+v; want nothing, every question failed or was refused", menus)
	}
	if len(record.rows) != 1 || record.lvls[0] != slog.LevelWarn || !strings.Contains(record.rows[0], "resource=ui_theme") {
		t.Fatalf("the log is %q at %v; want one warning naming ui_theme (a refusal is not logged)", record.rows, record.lvls)
	}
	if strings.Contains(record.rows[0], "hunter2") || strings.Contains(record.rows[0], "alice") || strings.Contains(record.rows[0], "10.0.0.7") {
		t.Errorf("the log holds the person or the text of the error: %q", record.rows[0])
	}
	for _, e := range entries {
		if asked[e.resource] != 1 {
			t.Errorf("%s was asked %d times; want once", e.resource, asked[e.resource])
		}
	}

	record.rows, record.lvls = nil, nil
	yes := func(context.Context, z0.Request, z0.Principal) error { return nil }
	want := []menuConfig{{Links: []linkConfig{entries[0].link}}, {System: true, Links: []linkConfig{entries[1].link}}}
	if menus := menusOf(shownTo(entries, mayOf(answersOf(t.Context(), z0.Principal{Actor: "alice"}, yes)), nil)); !reflect.DeepEqual(menus, want) || len(record.rows) != 0 {
		t.Errorf("an answer of yes gave the menu %+v and the log %q; want %+v and no log", menus, record.rows, want)
	}
}

// The group of the system is what the app serves and New was not given, read once from the entry document of the API; the module's own two
// resources are in it even when the application lists them. An answer that is no entry is no group, and the next request asks again.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestTheSystemGroupIsWhatTheAppServesAndNewWasNotGiven(t *testing.T) {
	record := &logged{}
	before := slog.Default()
	slog.SetDefault(slog.New(record))
	t.Cleanup(func() { slog.SetDefault(before) })
	u, err := New([]z0.Interface{UITheme{}, ownRow{}}, WithSession(session()))
	if err != nil {
		t.Fatal(err)
	}
	if len(u.entries) != 1 || u.entries[0].system || u.entries[0].link != (linkConfig{Path: "/own_rows", Label: "Own rows", One: "own row"}) {
		t.Fatalf("the application's own entries are %+v; want the own rows alone", u.entries)
	}
	asked, answer := 0, `<html>`
	system := u.systemOf(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.Path != "/" || r.Header.Get("Accept") != "application/vnd.z0+json" {
			t.Errorf("the menu asked %s for %s", r.URL.Path, r.Header.Get("Accept"))
		}
		_, _ = io.WriteString(w, answer)
	}))
	r := httptest.NewRequest("GET", "/app", nil)
	if got, _ := system(r); len(got) != 0 || len(record.rows) != 1 {
		t.Errorf("an answer that is no entry gave %+v and the log %q; want no group and one warning", got, record.rows)
	}
	// what waits for a person and what they may do come first, and what is read on the page of another is not there
	answer = `{"_links":{"item":[{"name":"own_row","href":"/base/own_rows"},{"name":"ui_theme","href":"/base/ui_themes"},{"name":"api_key","href":"/base/api_keys"},
		{"name":"approval","href":"/base/approvals"},{"name":"approval_request","href":"/base/approval_requests"},{"name":"decision","href":"/base/decisions"},{"name":"decision_version","href":"/base/decision_versions"},
		{"name":"flow","href":"/base/flows"},{"name":"flow_run","href":"/base/flow_runs"},{"name":"flow_scan","href":"/base/flow_scans"},{"name":"flow_step","href":"/base/flow_steps"},{"name":"flow_task","href":"/base/flow_tasks"},
		{"name":"flow_version","href":"/base/flow_versions"},{"name":"flow_wait","href":"/base/flow_waits"},{"name":"setting","href":"/base/settings"}]}}`
	want := []menuEntry{
		{resource: "approval_request", system: true, link: linkConfig{Path: "/approval_requests", Label: "Approvals", One: "request for approval"}},
		{resource: "decision", system: true, link: linkConfig{Path: "/decisions", Label: "Rules", One: "rule"}},
		{resource: "flow", system: true, link: linkConfig{Path: "/flows", Label: "Flows", One: "flow"}},
		{resource: "flow_run", system: true, link: linkConfig{Path: "/flow_runs", Label: "Flow runs", One: "flow run"}},
		{resource: "setting", system: true, link: linkConfig{Path: "/settings", Label: "Settings", One: "setting"}},
		{resource: "api_key", system: true, link: linkConfig{Path: "/api_keys", Label: "API keys", One: "API key"}},
		{resource: "flow_task", system: true, link: linkConfig{Path: "/flow_tasks", Label: "Flow tasks", One: "flow task"}},
		{resource: "ui_theme", system: true, link: linkConfig{Path: "/ui_themes", Label: "Themes", One: "theme"}},
	}
	for i := range want {
		want[i].link.Resource = want[i].resource // the page of its rule finds what the menu calls it
	}
	for range 3 {
		if got, _ := system(r); !reflect.DeepEqual(got, want) {
			t.Fatalf("the group is %+v; want %+v", got, want)
		}
	}
	if asked != 2 {
		t.Errorf("the API was asked %d times; want 2: once for the answer that was none, once for the one that is kept", asked)
	}
}

// A module's resource that an edge of the application's own names is given to New, and stands in the group of the system when WithSystem says so.
func TestAModulesResourceThatNewHasToBeGivenStandsWithTheSystem(t *testing.T) {
	t.Parallel()
	if _, err := New([]z0.Interface{workRow{}}, WithSession(session())); err == nil {
		t.Fatal("New took an edge to a resource it was not given, so nothing here needs WithSystem")
	}
	u, err := New([]z0.Interface{moduleRow{}, workRow{}}, WithSession(session()), WithSystem(moduleRow{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(u.entries) != 1 || u.entries[0].resource != "work_row" || u.entries[0].system {
		t.Errorf("the application's own entries are %+v; want the work rows alone", u.entries)
	}
	system, _ := u.systemOf(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"_links":{"item":[{"name":"module_row","href":"/module_rows"},{"name":"work_row","href":"/work_rows"}]}}`)
	}))(httptest.NewRequest("GET", "/app", nil))
	if want := []menuEntry{{resource: "module_row", system: true, link: linkConfig{Path: "/module_rows", Label: "Module rows", One: "module row", Resource: "module_row"}}}; !reflect.DeepEqual(system, want) {
		t.Errorf("the group of the system is %+v; want %+v", system, want)
	}
	for name, s := range map[string]z0.Interface{"one that New was not given": ownRow{}, "none": nil} {
		if _, err := New([]z0.Interface{moduleRow{}, workRow{}}, WithSession(session()), WithSystem(s)); err == nil || !strings.Contains(err.Error(), "WithSystem") {
			t.Errorf("WithSystem of %s: %v, want it refused", name, err)
		}
	}
}

type moduleRow struct{ z0.Schema }

func (moduleRow) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(10)} }

type workRow struct{ z0.Schema }

func (workRow) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(10)} }
func (workRow) Edges() []z0.Edge   { return []z0.Edge{z0.To("module_row", moduleRow{})} }

type ownRow struct{ z0.Schema }

func (ownRow) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(10)} }

func TestTheNameOfAnApplicationIsTheLastWordOfItsModule(t *testing.T) {
	t.Parallel()
	for module, want := range map[string]string{
		"github.com/acme/purchase-orders":    "Purchase orders",
		"github.com/acme/purchase-orders/v2": "Purchase orders",
		"shop":                               "Shop",
		"command-line-arguments":             "z0",
		"":                                   "z0",
	} {
		if got := moduleName(module); got != want {
			t.Errorf("moduleName(%q) = %q; want %q", module, got, want)
		}
	}
	for _, o := range []Option{WithName(" "), WithBreakpoint(0), WithBreakpoint(-1)} {
		if _, err := New([]z0.Interface{ownRow{}}, WithSession(session()), o); err == nil {
			t.Error("New took an empty name or a breakpoint that is no width")
		}
	}
}

func TestThePageSaysWhoIsSignedInByTheClaimsElseTheActor(t *testing.T) {
	t.Parallel()
	for want, claims := range map[userConfig]map[string]any{
		{Name: "Ada Lovelace", Detail: "ada@example.com"}: {"name": "Ada Lovelace", "email": "ada@example.com"},
		{Name: "ada@example.com"}:                         {"name": " ", "email": "ada@example.com"},
		{Name: "u-1"}:                                     {"name": 7},
	} {
		if got := userOf(z0.Principal{Actor: "u-1", Claims: claims}); got != want {
			t.Errorf("userOf(%v) = %+v; want %+v", claims, got, want)
		}
	}
}

func TestAPluralIsMadeReadableForAMenu(t *testing.T) {
	t.Parallel()
	for plural, want := range map[string]string{
		"orders":          "Orders",
		"purchase_orders": "Purchase orders",
		"ui_appearances":  "Ui appearances",
		"api_keys":        "API keys", // the short forms, as people write them
		"oauth_grants":    "OAuth grants",
		"apiary_rows":     "Apiary rows", // whole words of the list and no other
		"a_b_c":           "A b c",
		"x2_rows":         "X2 rows",
		"é_x":             "É x",
		"":                "",
	} {
		if got := readable(plural); got != want {
			t.Errorf("readable(%q) = %q; want %q", plural, got, want)
		}
	}
}

func TestFindingAssistantCommandsDoesNotAddClientAdministration(t *testing.T) {
	t.Parallel()
	u := &UI{}
	shown := []menuEntry{{resource: "oauth_client", group: "People", link: linkConfig{Path: "/oauth_clients"}}}
	for _, admin := range []bool{false, true} {
		menu, others := u.forMenu(shown, func(n need) bool { return admin && n == (need{"decision", z0.OpList}) })
		if admin && !reflect.DeepEqual(menu, shown) || !admin && (len(menu) != 0 || len(others) != 1 || others[0].Path != "/oauth_clients") {
			t.Error(admin, menu, others)
		}
	}
}
