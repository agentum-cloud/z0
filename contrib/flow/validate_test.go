// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow_test

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/flow"
)

// faults is every fault of a definition as "pointer code", in the order the validator found them.
func faults(t *testing.T, def string) []string {
	t.Helper()
	if _, err := flow.Schemas(app); err != nil {
		t.Fatal(err)
	}
	err := flow.Validate([]byte(def))
	if err == nil {
		return nil
	}
	var out []string
	for _, e := range err.(interface{ Unwrap() []error }).Unwrap() {
		fe := e.(z0.FieldError)
		out = append(out, fe.Field+" "+fe.Code)
		if fe.Detail == "" {
			t.Errorf("%s %s has no detail", fe.Field, fe.Code)
		}
	}
	return out
}

func wrap(nodes string) string { return `{"schema":1,"on":"order","nodes":[` + nodes + `]}` }

const (
	call = `{"name":"a","kind":"call","target":{"resource":"order","control":"create"}`
	d    = "/definition"
	n0   = "/definition/nodes/0"
	n1   = "/definition/nodes/1"
)

// TestValidatorRefusesEveryClause: every refused clause of the grammar, each at its pointer, and every fault of one document in one answer.
func TestValidatorRefusesEveryClause(t *testing.T) {
	many := make([]string, 101)
	for i := range many {
		many[i] = `{"name":"n` + strconv.Itoa(i) + `","kind":"call","target":{"resource":"order","control":"create"}}`
	}
	cases := []struct {
		name, def string
		want      []string
	}{
		{"valid", good, nil},
		{"syntax", `{`, []string{d + " syntax"}},
		{"too large", `{"schema":1,"nodes":[],"x":"` + strings.Repeat("a", 262144) + `"}`, []string{d + " too_large"}},
		{"101 nodes", wrap(strings.Join(many, ",")), []string{d + "/nodes too_large"}},
		{"duplicate key at depth 4", wrap(`{"name":"a","kind":"call","target":{"resource":"order","control":"create","control":"pay"}}`), []string{n0 + "/target/control duplicate_key"}},
		{"unknown top member", `{"schema":1,"nodes":[` + call + `}],"extra":1}`, []string{d + "/extra unknown_member"}},
		{"unknown node member", wrap(call + `,"each":[]}`), []string{n0 + "/each unknown_member"}},
		{"schema 2", `{"schema":2,"nodes":[` + call + `}]}`, []string{d + "/schema schema"}},
		{"no schema", `{"nodes":[` + call + `}]}`, []string{d + "/schema schema"}},
		{"no nodes", `{"schema":1}`, []string{d + "/nodes schema"}},
		{"unknown on", `{"schema":1,"on":"nothing","nodes":[` + call + `}]}`, []string{d + "/on unknown_target"}},
		{"bad name", wrap(`{"name":"A","kind":"call","target":{"resource":"order","control":"create"}}`), []string{n0 + "/name bad_name"}},
		{"reserved name", wrap(`{"name":"fail","kind":"call","target":{"resource":"order","control":"create"}}`), []string{n0 + "/name bad_name"}},
		{"duplicate name", wrap(call + `},` + call + `}`), []string{n1 + "/name duplicate_name"}},
		{"after itself", wrap(call + `,"after":["a"]}`), []string{n0 + "/after/0 after_not_earlier"}},
		{"after a later one", wrap(call + `,"after":["b"]},{"name":"b","kind":"call","target":{"resource":"order","control":"create"}}`), []string{n0 + "/after/0 after_not_earlier"}},
		{"after unknown", wrap(call + `,"after":["zz"]}`), []string{n0 + "/after/0 unknown_node"}},
		{"retry no max", wrap(call + `,"retry":{"backoff":"5s"}}`), []string{n0 + "/retry retry_unbounded"}},
		{"retry max 11", wrap(call + `,"retry":{"max":11}}`), []string{n0 + "/retry/max retry_max"}},
		{"retry max 0", wrap(call + `,"retry":{"max":0}}`), []string{n0 + "/retry/max retry_max"}},
		{"retry max 1.5", wrap(call + `,"retry":{"max":1.5}}`), []string{n0 + "/retry/max retry_max"}},
		{"retry max 10 ok", wrap(call + `,"retry":{"max":10}}`), nil},
		{"retry bad backoff", wrap(call + `,"retry":{"max":2,"backoff":"1d"}}`), []string{n0 + "/retry/backoff bad_duration"}},
		{"wait for without timeout", wrap(`{"name":"w","kind":"wait","for":{"resource":"order","where":{"field":"status","eq":"paid"}}}`), []string{n0 + " wait_no_timeout"}},
		{"wait for with timeout ok", wrap(`{"name":"w","kind":"wait","timeout":"1h","for":{"resource":"order","where":{"field":"status","eq":"paid"}}}`), nil},
		{"wait neither", wrap(`{"name":"w","kind":"wait"}`), []string{n0 + " schema"}},
		{"wait both", wrap(`{"name":"w","kind":"wait","delay":"1h","timeout":"1h","for":{"resource":"order","where":{"field":"status","eq":"paid"}}}`), []string{n0 + " schema"}},
		{"delay day", wrap(`{"name":"w","kind":"wait","delay":"1d"}`), []string{n0 + "/delay bad_duration"}},
		{"delay zero", wrap(`{"name":"w","kind":"wait","delay":"0s"}`), []string{n0 + "/delay bad_duration"}},
		{"delay fraction", wrap(`{"name":"w","kind":"wait","delay":"1.5h"}`), []string{n0 + "/delay bad_duration"}},
		{"delay over 90 days", wrap(`{"name":"w","kind":"wait","delay":"2161h"}`), []string{n0 + "/delay bad_duration"}},
		{"delay 90 days ok", wrap(`{"name":"w","kind":"wait","delay":"2160h"}`), nil},
		{"timeout bad", wrap(call + `,"timeout":"soon"}`), []string{n0 + "/timeout bad_duration"}},
		{"ref target", wrap(`{"name":"a","kind":"call","target":{"resource":{"ref":"$trigger.title"},"control":"create"}}`), []string{n0 + "/target/resource target_not_literal"}},
		{"unknown target control", wrap(`{"name":"a","kind":"call","target":{"resource":"order","control":"explode"}}`), []string{n0 + "/target unknown_target"}},
		{"unknown target resource", wrap(`{"name":"a","kind":"call","target":{"resource":"nothing","control":"create"}}`), []string{n0 + "/target unknown_target"}},
		{"two compensates", wrap(call + `,"compensate":[{"resource":"order","control":"ship"},{"resource":"order","control":"pay"}]}`), []string{n0 + "/compensate compensate_many"}},
		{"compensate on a wait", wrap(`{"name":"w","kind":"wait","delay":"1h","compensate":{"resource":"order","control":"ship"}}`), []string{n0 + "/compensate compensate_on_wait"}},
		{"compensate on a switch", wrap(`{"name":"s","kind":"switch","cases":[{"when":{"field":"amount","gt":5},"then":"z"}],"default":"z","compensate":{"resource":"order","control":"ship"}},{"name":"z","kind":"wait","delay":"1h"}`), []string{n0 + "/compensate compensate_on_wait"}},
		{"compensate on an fn", wrap(`{"name":"f","kind":"fn","func":"x","compensate":{"resource":"order","control":"ship"}}`), []string{n0 + "/func unknown_function", n0 + "/compensate compensate_on_wait"}},
		{"ref compensate", wrap(call + `,"compensate":{"resource":"order","control":{"ref":"$trigger.title"}}}`), []string{n0 + "/compensate/control target_not_literal"}},
		{"unknown compensate", wrap(call + `,"compensate":{"resource":"order","control":"explode"}}`), []string{n0 + "/compensate unknown_target"}},
		{"switch no cases", wrap(`{"name":"s","kind":"switch","cases":[],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}`), []string{n0 + "/cases switch_cases"}},
		{"switch 17 cases", wrap(`{"name":"s","kind":"switch","cases":[` + strings.Repeat(`{"when":{"field":"amount","gt":5},"then":"z"},`, 16) + `{"when":{"field":"amount","gt":5},"then":"z"}],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}`), []string{n0 + "/cases switch_cases"}},
		{"switch no default", wrap(`{"name":"s","kind":"switch","cases":[{"when":{"field":"amount","gt":5},"then":"z"}]},{"name":"z","kind":"wait","delay":"1h"}`), []string{n0 + " switch_no_default"}},
		{"then not later", wrap(`{"name":"a","kind":"wait","delay":"1h"},{"name":"s","kind":"switch","after":["a"],"cases":[{"when":{"field":"amount","gt":5},"then":"a"}],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}`), []string{n1 + "/cases/0/then then_not_later"}},
		{"default unknown", wrap(`{"name":"s","kind":"switch","cases":[{"when":{"field":"amount","gt":5},"then":"z"}],"default":"q"},{"name":"z","kind":"wait","delay":"1h"}`), []string{n0 + "/default unknown_node"}},
		{"on_error later ok", wrap(call + `,"on_error":"z"},{"name":"z","kind":"wait","delay":"1h"}`), nil},
		{"on_error not later", wrap(`{"name":"z","kind":"wait","delay":"1h"},{"name":"a","kind":"call","after":["z"],"target":{"resource":"order","control":"create"},"on_error":"z"}`), []string{n1 + "/on_error then_not_later"}},
		{"each", wrap(`{"name":"a","kind":"each"}`), []string{n0 + "/kind not_supported"}},
		{"sub-flow", wrap(`{"name":"a","kind":"flow"}`), []string{n0 + "/kind not_supported"}},
		{"agent", wrap(`{"name":"a","kind":"agent"}`), []string{n0 + "/kind not_supported"}},
		{"decide", wrap(`{"name":"a","kind":"decide"}`), []string{n0 + "/kind not_supported"}},
		{"parallel", wrap(`{"name":"a","kind":"parallel"}`), []string{n0 + "/kind not_supported"}},
		{"fn unregistered", wrap(`{"name":"f","kind":"fn","func":"round"}`), []string{n0 + "/func unknown_function"}},
		{"not in a condition", wrap(`{"name":"s","kind":"switch","cases":[{"when":{"not":{"field":"amount","gt":5}},"then":"z"}],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}`), []string{n0 + "/cases/0/when/not not_refused", n0 + "/cases/0/when missing_operator"}},
		{"an exists node is not in the grammar", wrap(`{"name":"s","kind":"switch","cases":[{"when":{"exists":{"resource":"order","field":"id"}},"then":"z"}],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}`), []string{n0 + "/cases/0/when/exists unknown_key", n0 + "/cases/0/when missing_operator"}},
		{"a secret of the trigger", wrap(`{"name":"s","kind":"switch","cases":[{"when":{"field":"title","eq":{"ref":"$trigger.note"}},"then":"z"}],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}`), []string{n0 + "/cases/0/when/eq/ref secret_field"}},
		{"a secret tested", wrap(`{"name":"s","kind":"switch","cases":[{"when":{"field":"note","eq":"x"},"then":"z"}],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}`), []string{n0 + "/cases/0/when/field secret_field"}},
		{"unknown path", wrap(`{"name":"s","kind":"switch","cases":[{"when":{"field":"nothing","eq":"x"},"then":"z"}],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}`), []string{n0 + "/cases/0/when/field unknown_path"}},
		{"kind mismatch", wrap(`{"name":"s","kind":"switch","cases":[{"when":{"field":"amount","gt":"many"},"then":"z"}],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}`), []string{n0 + "/cases/0/when/gt kind_mismatch"}},
		{"a step that is not earlier", wrap(`{"name":"s","kind":"switch","cases":[{"when":{"field":"amount","gt":{"ref":"$steps.b.amount"}},"then":"b"}],"default":"b"},{"name":"b","kind":"call","target":{"resource":"order","control":"create"}}`), []string{n0 + "/cases/0/when/gt/ref unknown_path"}},
		{"a step that is earlier", wrap(call + `},{"name":"s","kind":"switch","after":["a"],"cases":[{"when":{"field":"amount","gt":{"ref":"$steps.a.amount"}},"then":"z"}],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}`), nil},
		{"call input", wrap(call + `,"input":{"title":"x","amount":{"ref":"$trigger.amount"}}}`), nil},
		{"call input unknown field", wrap(call + `,"input":{"nothing":"x"}}`), []string{n0 + "/input/nothing unknown_path"}},
		{"call input secret ref", wrap(call + `,"input":{"title":{"ref":"$trigger.note"}}}`), []string{n0 + "/input/title secret_field"}},
		{"call input wrong kind", wrap(call + `,"input":{"amount":"many"}}`), []string{n0 + "/input/amount kind_mismatch"}},
		{"on with no trigger slot", `{"schema":1,"nodes":[` + call + `,"input":{"title":{"ref":"$trigger.title"}}}]}`, []string{n0 + "/input/title unknown_path"}},
		{"input declared", `{"schema":1,"input":[{"name":"qty","kind":"int"}],"nodes":[` + call + `,"input":{"amount":{"ref":"$input.qty"}}}]}`, nil},
		{"nodes of the wrong type", `{"schema":1,"nodes":5}`, []string{d + "/nodes schema"}},
		{"no nodes at all", `{"schema":1,"nodes":[]}`, []string{d + "/nodes schema"}},
		{"target resource of the wrong type", wrap(`{"name":"a","kind":"call","target":{"resource":5,"control":"create"}}`), []string{n0 + "/target/resource schema"}},
		{"an edge is a field", `{"schema":1,"on":"line","nodes":[{"name":"s","kind":"switch","cases":[{"when":{"field":"order_id","eq":"11111111-1111-4111-8111-111111111111"},"then":"z"}],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}]}`, nil},
		{"system fields are fields", wrap(`{"name":"s","kind":"switch","cases":[{"when":{"all":[{"field":"created_at","gt":{"now":"-1h"}},{"field":"created_by","eq":"x"},{"field":"id","eq":"11111111-1111-4111-8111-111111111111"}]},"then":"z"}],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}`), nil},
		{"top of the wrong type", `[]`, []string{d + " schema"}},
		{"name of the wrong type", wrap(`{"name":5,"kind":"call","target":{"resource":"order","control":"create"}}`), []string{n0 + "/name schema", n0 + "/name bad_name"}},
		{"kind of the wrong type", wrap(`{"name":"a","kind":5}`), []string{n0 + "/kind schema"}},
		{"note of the wrong type", wrap(call + `,"note":5}`), []string{n0 + "/note schema"}},
		{"connection of the wrong type", wrap(call + `,"connection":5}`), []string{n0 + "/connection schema"}},
		{"input not a list", `{"schema":1,"input":5,"nodes":[` + call + `}]}`, []string{d + "/input schema"}},
		{"input element not an object", `{"schema":1,"input":[5],"nodes":[` + call + `}]}`, []string{d + "/input/0 schema"}},
		{"input bad name and kind", `{"schema":1,"input":[{"name":"A","kind":"blob"}],"nodes":[` + call + `}]}`, []string{d + "/input/0/name bad_name", d + "/input/0/kind schema"}},
		{"target not an object", wrap(`{"name":"a","kind":"call","target":"x"}`), []string{n0 + "/target schema"}},
		{"after of the wrong type", wrap(call + `,"after":"a"}`), []string{n0 + "/after schema"}},
		{"after element of the wrong type", wrap(call + `,"after":[5]}`), []string{n0 + "/after/0 schema"}},
		{"node not an object", wrap(`5`), []string{n0 + " schema"}},
		{"disabled of the wrong type", wrap(call + `,"disabled":"yes"}`), []string{n0 + "/disabled schema"}},
		{"ui of the wrong type", wrap(call + `,"ui":5}`), []string{n0 + "/ui schema"}},
		{"call input not an object", wrap(call + `,"input":5}`), []string{n0 + "/input schema"}},
		{"wait for not an object", wrap(`{"name":"w","kind":"wait","timeout":"1h","for":5}`), []string{n0 + "/for schema"}},
		{"wait for an unknown resource", wrap(`{"name":"w","kind":"wait","timeout":"1h","for":{"resource":"zzz","where":{"field":"a","eq":1}}}`), []string{n0 + "/for/resource unknown_target"}},
		{"case not an object", wrap(`{"name":"s","kind":"switch","cases":[5],"default":"z"},{"name":"z","kind":"wait","delay":"1h"}`), []string{n0 + "/cases/0 schema"}},
		{"retry not an object", wrap(call + `,"retry":5}`), []string{n0 + "/retry schema"}},
		{"retry max a string", wrap(call + `,"retry":{"max":"3"}}`), []string{n0 + "/retry/max retry_max"}},
		{"all faults in one answer", wrap(`{"name":"a","kind":"call","target":{"resource":"order","control":"explode"},"retry":{"max":99},"timeout":"1d","after":["a"]}`), []string{n0 + "/after/0 after_not_earlier", n0 + "/target unknown_target", n0 + "/retry/max retry_max", n0 + "/timeout bad_duration"}},
		{"note too long", wrap(call + `,"note":"` + strings.Repeat("a", 2001) + `"}`), []string{n0 + "/note too_large"}},
		{"ui too large", wrap(call + `,"ui":{"x":"` + strings.Repeat("a", 4100) + `"}}`), []string{n0 + "/ui too_large"}},
	}
	if len(cases) < 40 {
		t.Fatalf("only %d cases", len(cases))
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := faults(t, c.def)
			if !slices.Equal(got, c.want) {
				t.Errorf("got  %v\nwant %v", got, c.want)
			}
		})
	}
}

// TestTheExampleOfTheDocsIsValid: the first JSON block of docs/flow.md is a definition the validator accepts.
func TestTheExampleOfTheDocsIsValid(t *testing.T) {
	b, err := os.ReadFile("../../docs/flow.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "```json\n")
	block, _, ok2 := strings.Cut(rest, "```")
	if !ok || !ok2 {
		t.Fatal("no JSON block in docs/flow.md")
	}
	if got := faults(t, block); got != nil {
		t.Fatalf("the example is refused: %v", got)
	}
}

// TestSchemasHoldsOneCatalogue: a process checks definitions against one catalogue; another list of schemas, or another option, is refused.
func TestSchemasHoldsOneCatalogue(t *testing.T) {
	if _, err := flow.Schemas(app); err != nil {
		t.Fatal(err)
	}
	if _, err := flow.Schemas(app); err != nil {
		t.Fatalf("the same list twice: %v", err)
	}
	if _, err := flow.Schemas([]z0.Interface{Order{}}); err == nil || !strings.Contains(err.Error(), "another catalogue") {
		t.Fatalf("another list: %v", err)
	}
	if _, err := flow.Schemas(app, flow.WithAuthorityTTL(time.Hour)); err == nil {
		t.Fatal("another option")
	}
	if _, err := flow.Schemas([]z0.Interface{Bare{}}); err == nil || strings.Contains(err.Error(), "another catalogue") {
		t.Fatal("a schema z0 refuses was taken")
	}
	if _, err := flow.Schemas(append(append([]z0.Interface(nil), app...), flow.Flow{})); err == nil || !strings.Contains(err.Error(), "would clash") {
		t.Fatalf("a schema of the module's own name given by the app: %v", err)
	}
}

// TestAnAppSchemaOfEachOfTheModulesNamesIsRefused: Schemas refuses an app type that takes a name of the module.
func TestAnAppSchemaOfEachOfTheModulesNamesIsRefused(t *testing.T) {
	for name, sc := range map[string]z0.Interface{"flow": Flow{}, "flow_version": FlowVersion{}, "flow_run": FlowRun{}, "flow_step": FlowStep{}, "flow_connection": FlowConnection{}, "flow_task": FlowTask{}, "flow_trigger": FlowTrigger{}} {
		if _, err := flow.Schemas(append(append([]z0.Interface(nil), app...), sc)); err == nil || !strings.Contains(err.Error(), "would clash") || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// one is the body of the app types that take a name of the module.
type one struct{ z0.Schema }

func (one) Fields() []z0.Field { return []z0.Field{z0.String("name")} }

type FlowVersion struct{ one }
type FlowRun struct{ one }
type FlowStep struct{ one }
type FlowConnection struct{ one }
type FlowTask struct{ one }
type FlowTrigger struct{ one }
