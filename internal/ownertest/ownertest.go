// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package ownertest is the owner of an application in the tests of examples/. An example starts closed, as every application does, and its test opens it by the
// requests that an owner's screen sends: a rule, a version of it, and the version put in force. Only a test imports it.
package ownertest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
)

// rule is an entry of the list that PutInForce takes: the whole table of a resource or, with extend, inputs and rows beside those in force.
type rule struct {
	Name, Resource string
	Extend         bool
	Replaces       []string // allow rows covered by the extension
	Table          map[string]any
}

// Bearer signs a request with a token.
func Bearer(token string) func(*http.Request) *http.Request {
	return func(r *http.Request) *http.Request {
		r.Header.Set("Authorization", "Bearer "+token)
		return r
	}
}

// PutInForce sends app, as the owner that sign makes of a request, what puts each table of rules in force: a JSON list of {"name", "resource", "table"}, with
// "extend": true where the inputs and rows of the table are added to the one in force. The requests are of this machine, for localhost. It ends at the first
// that is refused, and says which.
func PutInForce(app http.Handler, sign func(*http.Request) *http.Request, rules []byte) error {
	var list []rule
	if err := decode(rules, &list); err != nil {
		return err
	}
	o := owner{app, sign}
	for _, r := range list {
		if err := o.put(r); err != nil {
			return fmt.Errorf("the rule %q of %s: %w", r.Name, r.Resource, err)
		}
	}
	return nil
}

type owner struct {
	app  http.Handler
	sign func(*http.Request) *http.Request
}

func (o owner) put(r rule) error {
	type decision struct {
		ID     string
		Active string `json:"active_version_id"`
	}
	var there struct{ Items []decision }
	if _, err := o.ask("GET", "/decisions?resource="+url.QueryEscape(r.Resource), nil, "", &there); err != nil {
		return err
	}
	var its decision
	if len(there.Items) > 0 {
		its = there.Items[0]
	} else if _, err := o.ask("POST", "/decisions", map[string]any{"name": r.Name, "resource": r.Resource}, "", &its); err != nil {
		return err
	}
	table := r.Table
	if r.Extend {
		var now struct{ Table map[string]any }
		if _, err := o.ask("GET", "/decision_versions/"+its.Active, nil, "", &now); err != nil {
			return err
		}
		table = now.Table
		for _, key := range r.Replaces {
			rows, _ := table["rows"].([]any)
			i := slices.IndexFunc(rows, func(item any) bool {
				row, _ := item.(map[string]any)
				then, _ := row["then"].(map[string]any)
				return row["key"] == key && then["effect"] == "allow"
			})
			if i < 0 {
				return fmt.Errorf("no allow row %q to replace", key)
			}
			table["rows"] = slices.Delete(rows, i, i+1)
		}
		for _, part := range []string{"inputs", "rows"} {
			old, _ := table[part].([]any)
			more, _ := r.Table[part].([]any)
			if len(more) > 0 {
				table[part] = append(old, more...)
			}
		}
	}
	var version struct {
		ID       string
		Warnings []struct{ Code, Field string }
	}
	if _, err := o.ask("POST", "/decision_versions", map[string]any{"decision_id": its.ID, "reason": "The rules of the test", "table": table}, "", &version); err != nil {
		return err
	}
	for _, w := range version.Warnings {
		if w.Code == "row_idle" {
			return fmt.Errorf("%s at %s", w.Code, w.Field)
		}
	}
	etag, err := o.ask("GET", "/decisions/"+its.ID, nil, "", nil)
	if err != nil {
		return err
	}
	_, err = o.ask("POST", "/decisions/"+its.ID+"/activate", map[string]any{"active_version_id": version.ID}, etag, nil)
	return err
}

// ask sends one request and reads its answer into into, and gives the ETag. An answer that is no 2xx is an error.
func (o owner) ask(method, path string, body any, ifMatch string, into any) (etag string, err error) {
	var b []byte
	if body != nil {
		if b, err = json.Marshal(body); err != nil {
			return "", err
		}
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Host, r.RemoteAddr = "localhost", "127.0.0.1:5000"
	r.Header.Set("Content-Type", "application/json")
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	w := httptest.NewRecorder()
	o.app.ServeHTTP(w, o.sign(r))
	if w.Code/100 != 2 {
		return "", fmt.Errorf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	if into != nil {
		err = decode(w.Body.Bytes(), into)
	}
	return w.Header().Get("ETag"), err
}

// decode keeps a number as it is written.
func decode(b []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode(into)
}
