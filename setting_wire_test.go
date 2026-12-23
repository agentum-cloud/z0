// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
)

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
	if _, b := send(t, "GET", ts.URL+"/openapi.json", "", ""); json.Unmarshal([]byte(b), &doc) != nil || len(doc.S) != 8 || doc.S["z0.policy.path_depth"] == nil || doc.S["z0.store.list_timeout"] == nil || doc.S["z0.flow.wait_timeout"] == nil || doc.S["z0.flow.wait_poll"] == nil || doc.S["z0.flow.each_max"] == nil || doc.S["z0.data.erase_set_max"] == nil {
		t.Fatalf("an app with no setting of its own lists %v, want the eight of core", doc.S)
	}
	if !strings.Contains(b.String(), "not registered") { // core's are, so the app has a snapshot, which names a setting read but never registered
		t.Fatalf("a setting read and not registered is not logged: %s", b)
	}
}

func TestOpenAPIListsTheSettings(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Tuned{}}, plugSettings(sMax, sDur, sOn, sTag))
	_, b := send(t, "GET", ts.URL+"/openapi.json", "", "")
	var doc struct {
		S map[string]map[string]any `json:"x-z0-settings"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil || len(doc.S) != 12 { // the four and the eight of core
		t.Fatalf("%v %v", err, doc.S)
	}
	d := fmt.Sprint(doc.S["t.api.wait"])
	if !strings.Contains(d, "x-z0-unit:ms") || !strings.Contains(d, "maximum:60000") || !strings.Contains(d, "minimum:1000") || !strings.Contains(fmt.Sprint(doc.S["t.api.wait"]["default"]), "2000") {
		t.Errorf("duration: %v", d)
	}
	if d := fmt.Sprint(doc.S["t.api.mode"]); !strings.Contains(d, "enum:[a b]") || !strings.Contains(d, "live:true") || strings.Contains(d, "scope:") { // no scope member: who may write a key is a row of the policy
		t.Errorf("string: %v", d)
	}
}

// The document lists declarations, never a value of the environment, whoever asks; a redacted setting shows no default either.
func TestTheDocumentHoldsNoValueOfTheEnvironmentAndNoDefaultOfARedactedSetting(t *testing.T) {
	t.Parallel()
	hosts := &Setting[string]{Key: "t.http.allowed_hosts", Default: "internal.example", OneOf: []string{"internal.example", "b"}, Redacted: true}
	port := &Setting[int]{Key: "t.http.port", Default: 7431, Min: 7000, Max: 7999, Redacted: true}
	_, ts := postgresApp(t, []Interface{Tuned{}}, plugSettings(hosts, port, sMax))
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
	if _, has := doc.S["t.http.allowed_hosts"]["default"]; has {
		t.Error("a redacted setting lists its default")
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
