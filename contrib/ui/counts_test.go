// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// The rule that z0 UI writes when its owner says "how many warnings the one who made this invoice has": the edge of the warning beside who wrote the record judged.
const (
	warningsOfMaker = `{"name":"warnings","value":{"count":{"resource":"warning","where":{"field":"account_id","eq":{"ref":"$record.created_by"}}}}}`
	tooMany         = `{"field":"$input.warnings","gt":3}`
	ownersRow       = `{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}}`
	everybodyRow    = `{"key":"all","when":{"field":"$request.action","in":["get","list","create","approve","patch"]},"then":{"effect":"allow"}}`
)

// force saves a rule of a resource and puts it in force, with whatever the save has to say of it.
func (s *shop) force(resource string, table json.RawMessage) {
	s.t.Helper()
	rule, version := s.save(resource, table)
	s.want(200, shopOwner, "POST", "/decisions/"+rule["id"].(string)+"/activate", `{"active_version_id":"`+version["id"].(string)+`"}`, int(rule["version"].(float64)))
}

func counting(inputs string, rows ...string) json.RawMessage {
	return json.RawMessage(`{"hit":"PRIORITY","inputs":[` + inputs + `],"outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}`)
}

// TestACountOfWhoeverMadeTheRecord: a line that refuses above 3 warnings of whoever made the invoice holds for an approval, and for a create, whose maker is who asks;
// the other way round counts what somebody made. One whose name is no id has none, and an invoice that nobody made, or a warning of nobody, leaves no count.
//
//testhygiene:serial newShop sets Z0_OWNER
func TestACountOfWhoeverMadeTheRecord(t *testing.T) {
	s := newShop(t, "offered")
	s.choose("warning", `{"name":"owners"}`)
	s.choose("shift", `{"name":"owners"}`)
	warn := func(name string) {
		t.Helper()
		s.want(201, shopOwner, "POST", "/warnings", `{"reason":"late","account_id":"`+s.ids[name]+`"}`, 0)
	}
	deny := func(action string) string {
		return `{"key":"too-many-to-` + action + `","when":{"all":[{"field":"$request.action","eq":"` + action + `"},{"field":"$actor.owner","eq":false},` + tooMany + `]},"then":{"effect":"deny"}}`
	}
	invoice := func(who string) string {
		t.Helper()
		return "/invoices/" + s.want(201, who, "POST", "/invoices", `{"customer":"Florist","amount":"10.00","issued":"2026-12-01"}`, 0)["id"].(string)
	}
	s.force("invoice", counting(warningsOfMaker, deny("approve"), deny("create"), ownersRow, everybodyRow))
	bobs, more, lans := invoice("bob"), invoice("bob"), invoice(shopOwner)
	for range 3 {
		warn("bob")
	}
	s.want(200, "cara", "POST", bobs+"/approve", "{}", 1) // three: no more than three
	invoice("bob")
	warn("bob")
	refused := func(who, method, path, body string, version int) {
		t.Helper()
		if code, doc := s.do(who, method, path, body, version); code != 403 || !strings.HasPrefix(fmt.Sprint(doc["row"]), "too-many-to-") {
			t.Errorf("%s: %s %s: %d %v, want it refused for the warnings", who, method, path, code, doc)
		}
	}
	refused("cara", "POST", more+"/approve", "{}", 1)
	refused("bob", "POST", "/invoices", `{"customer":"Florist","amount":"10.00","issued":"2026-12-01"}`, 0)
	s.want(200, shopOwner, "POST", more+"/approve", "{}", 1)
	invoice("cara")
	s.want(200, "cara", "POST", lans+"/approve", "{}", 1) // whoever made it signs in elsewhere, and is nobody of the list

	// of an invoice that nobody made nobody can tell: a line that refuses refuses, and one that allows is closed
	none := invoice("cara")
	if _, err := s.pool.Exec(t.Context(), "UPDATE invoices SET created_by = NULL WHERE id = $1", strings.TrimPrefix(none, "/invoices/")); err != nil {
		t.Fatal(err)
	}
	refused("cara", "POST", none+"/approve", "{}", 1)
	few := strings.Replace(strings.Replace(deny("approve"), `"gt":3`, `"lte":3`, 1), `"deny"`, `"allow"`, 1)
	s.force("invoice", counting(warningsOfMaker, few, ownersRow, strings.Replace(everybodyRow, `"approve",`, "", 1)))
	s.want(403, "cara", "POST", none+"/approve", "{}", 1)
	s.want(200, "cara", "POST", invoice("cara")+"/approve", "{}", 1)

	// a shift of nobody: without "only those that have one" no count is told, and with it the shifts of the maker are
	s.want(201, shopOwner, "POST", "/shifts", `{"day":"2026-01-05"}`, 0)
	s.want(201, shopOwner, "POST", "/shifts", `{"day":"2026-01-05","account_id":"`+s.ids["dave"]+`"}`, 0)
	shifts := `{"name":"shifts","value":{"count":{"resource":"shift","where":%s}}}`
	const ofMaker = `{"field":"account_id","eq":{"ref":"$record.created_by"}}`
	allow := `{"key":"on-duty","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$input.shifts","gte":1}]},"then":{"effect":"allow"}}`
	byDave := invoice("dave")
	// (one invoice for both: the refusal comes first, for the approval makes another version of it)
	for _, by := range []struct {
		where string
		code  int
	}{{ofMaker, 403}, {`{"all":[{"field":"account_id","ne":null},` + ofMaker + `]}`, 200}} {
		s.force("invoice", counting(fmt.Sprintf(shifts, by.where), allow, ownersRow, strings.Replace(everybodyRow, `"approve",`, "", 1)))
		if got, doc := s.do("cara", "POST", byDave+"/approve", "{}", 1); got != by.code {
			t.Errorf("an approval where the shifts of the maker are counted by %s: %d %v, want %d", by.where, got, doc, by.code)
		}
	}
}

// TestWhatIsToldOfACountOfTheMaker: who made a record is a field as any, so a refusal names a condition that counts by it only to whoever is shown it, and a trial
// computes it for nobody else.
//
//testhygiene:serial newShop sets Z0_OWNER
func TestWhatIsToldOfACountOfTheMaker(t *testing.T) {
	s := newShop(t, "offered")
	s.choose("warning", `{"name":"owners"}`)
	all := `{"key":"few","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$input.warnings","lt":1}]},"then":{"effect":"allow"}}`
	reads := func(fields string) string {
		return `{"key":"reads","when":{"field":"$request.action","in":["get","list","create"]},"then":{"effect":"allow"` + fields + `}}`
	}
	s.want(201, shopOwner, "POST", "/warnings", `{"reason":"late","account_id":"`+s.ids["bob"]+`"}`, 0)
	id := ""
	for fields, shown := range map[string]bool{"": true, `,"fields":["customer","amount"]`: false} {
		s.force("invoice", counting(warningsOfMaker, all, reads(fields)))
		if id == "" {
			id = s.want(201, "bob", "POST", "/invoices", `{"customer":"Florist","amount":"10.00","issued":"2026-12-01"}`, 0)["id"].(string)
		}
		code, doc := s.do(shopOwner, "POST", "/invoices/"+id+"/approve", "{}", 1)
		b, _ := json.Marshal(doc["near"])
		if code != 403 || strings.Contains(string(b), `/rows/0/when/all/1`) != shown {
			t.Errorf("with the maker shown %v, the refusal is %d and says %s", shown, code, b)
		}
	}
	// the owner tries it: what she is shown of every record, and no more
	s.force("invoice", counting(warningsOfMaker, all, ownersRow))
	rule := s.want(200, shopOwner, "GET", "/decisions?resource=invoice", "", 0)["items"].([]any)[0].(map[string]any)["id"].(string)
	table, _ := json.Marshal(counting(warningsOfMaker, all, ownersRow))
	try := `{"action":"approve","record_id":"` + id + `","table":` + string(table) + `,"facts":{"$actor.id":"` + s.ids["cara"] + `","$actor.owner":false}}`
	if doc := s.want(200, shopOwner, "POST", "/decisions/"+rule+"/evaluate", try, 0); doc["effect"] != "deny" {
		t.Errorf("tried as cara: %v", doc)
	}
	s.force("invoice", counting(warningsOfMaker, all, strings.Replace(ownersRow, `"allow"`, `"allow","fields":["customer","amount"]`, 1)))
	if doc := s.want(422, shopOwner, "POST", "/decisions/"+rule+"/evaluate", try, 0); doc["code"] != "not_shown" {
		t.Errorf("tried by an owner who is not shown who made it: %v", doc)
	}
}

// TestANumberOfOnesOwnIsOfWhatIsStored: what the box says of the record itself. A rule is asked before the write is stored, so the invoice that is being made is not in
// the count or the sum of one's own, and one that is changed is in it as it was.
//
//testhygiene:serial newShop sets Z0_OWNER
func TestANumberOfOnesOwnIsOfWhatIsStored(t *testing.T) {
	s := newShop(t, "offered")
	const mine = `"where":{"field":"created_by","eq":{"ref":"$actor.id"}}`
	deny := func(test string) string {
		return `{"key":"limit","when":{"all":[{"field":"$request.action","in":["create","patch"]},` + test + `]},"then":{"effect":"deny"}}`
	}
	body := func(amount string) string {
		return `{"customer":"Florist","amount":"` + amount + `","issued":"2026-12-01"}`
	}
	s.force("invoice", counting(`{"name":"total","value":{"sum":{"resource":"invoice","field":"amount",`+mine+`}}}`, deny(`{"field":"$input.total","gt":500}`), everybodyRow))
	first := "/invoices/" + s.want(201, "bob", "POST", "/invoices", body("900.00"), 0)["id"].(string) // its own 900 is not there yet
	s.want(403, "bob", "POST", "/invoices", body("1.00"), 0)
	s.want(403, "bob", "PATCH", first, `{"amount":"1.00"}`, 1) // it is there as it was, above
	small := "/invoices/" + s.want(201, "cara", "POST", "/invoices", body("10.00"), 0)["id"].(string)
	s.want(200, "cara", "PATCH", small, `{"amount":"900.00"}`, 1) // and below
	s.want(403, "cara", "PATCH", small, `{"amount":"10.00"}`, 2)

	s.force("invoice", counting(`{"name":"n","value":{"count":{"resource":"invoice",`+mine+`}}}`, deny(`{"field":"$input.n","gte":1}`), everybodyRow))
	s.want(201, "dave", "POST", "/invoices", body("1.00"), 0)
	s.want(403, "dave", "POST", "/invoices", body("1.00"), 0)
}
