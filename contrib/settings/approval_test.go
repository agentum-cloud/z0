// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// tableHead is the permission table of a resource: the first deny or allow row wins by priority, and with no row the request is denied.
const tableHead = `"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"}`

// allowRow lets every request through.
const allowRow = `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`

// fourEyesTables are the tables of the example four-eyes row on `setting` (docs/policy.md, "Approvals"): a patch of shop.api.rate is denied
// unless the request cites an approval_request that has a vote of approve by an account that is no author of the request. Every other
// request, and the two approval resources, are open.
const fourEyesTables = `[
{"name":"setting-four-eyes","resource":"setting","table":{` + tableHead + `,
 "inputs":[{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"},{"field":"by_author","eq":false}]}}}}],
 "rows":[{"key":"needs-approval","when":{"all":[{"field":"$request.action","in":["patch"]},{"field":"base","eq":"shop.api.rate"},
   {"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}},` + allowRow + `]}},
{"name":"allow-approval-request","resource":"approval_request","table":{` + tableHead + `,"rows":[` + allowRow + `]}},
{"name":"allow-approval","resource":"approval","table":{` + tableHead + `,"rows":[` + allowRow + `]}}]`

// patchCiting is a PATCH of a setting that cites the approval_request r ("" cites none), with the ETag the record has now.
func (h hi) patchCiting(tok, id, body, r string) (int, map[string]any) {
	h.t.Helper()
	send := func(method, body string, header map[string]string) (*http.Response, []byte) {
		req, _ := http.NewRequest(method, h.url+"/settings/"+id, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range header {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			h.t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		out, _ := io.ReadAll(resp.Body)
		return resp, out
	}
	resp, _ := send("GET", "", nil)
	header := map[string]string{"If-Match": resp.Header.Get("ETag")}
	if r != "" {
		header["Approval-Request"] = r
	}
	resp, out := send("PATCH", body, header)
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	return resp.StatusCode, m
}

// A change of a key whose row needs approval is an ordinary PATCH that cites an approval_request (core's, not the module's): refused with
// none, with one nobody voted on, and with one only its requester voted on; passes with the vote of a person who is no author of it, once.
func TestSettingChangeCitesARequest(t *testing.T) {
	t.Parallel()
	h := newHIWith(t, newPG(t), settings.Setting{}, []z0.Option{settings.Plugin(), platformtest.Fixture([]byte(fourEyesTables))})
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"20"}`), "id") // a create is no patch: the row leaves it open
	body := `{"value":"50"}`
	refused := func(what, tok, r string) {
		t.Helper()
		if c, m := h.patchCiting(tok, id, body, r); c != 403 || !strings.Contains(fmt.Sprint(m), "needs-approval") {
			t.Fatalf("%s: %d %v, want 403 needs-approval", what, c, m)
		}
	}
	refused("a patch citing no request", "ann", "")

	r := str(h.must(201, "ann", "POST", "/approval_requests", fmt.Sprintf(
		`{"operation":"patch_setting","record_id":%q,"input":%s,"expires_at":%q}`, id, body, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))), "id")
	vote := func(tok string) {
		h.must(201, tok, "POST", "/approvals", fmt.Sprintf(`{"approval_request_id":%q,"verdict":"approve"}`, r))
	}
	refused("a patch citing a request with no vote", "ann", r)
	vote("ann") // the requester is an author of it: the vote counts nothing
	refused("a patch citing a request only its requester voted on", "ann", r)
	h.reloaded()
	if got := h.probe(); got != "20 5" {
		t.Fatalf("a refused patch changed what Get answers: %s", got)
	}

	vote("bob")
	if c, m := h.patchCiting("ann", id, body, r); c != 200 || str(m, "value") != "50" {
		t.Fatalf("a patch citing a request a person voted on: %d %v", c, m)
	}
	h.waitProbe("50 5")
	if _, m := h.call("ann", "GET", "/approval_requests/"+r, ""); str(m, "status") != "used" {
		t.Fatalf("the request after its run: %v, want used", m)
	}
	if c, m := h.patchCiting("ann", id, `{"value":"60"}`, r); c != 409 {
		t.Fatalf("a second patch citing the same request: %d %v, want 409", c, m)
	}
	// the row names one key: another is written without a request
	h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.fixed","value":"9"}`)
}
