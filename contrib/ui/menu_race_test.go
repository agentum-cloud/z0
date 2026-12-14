// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
)

// A person who may not list a resource gets neither its path nor its title anywhere in the page, whatever the page holds besides the menu.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAPersonWhoMayNotListAResourceGetsNeitherItsPathNorItsTitle(t *testing.T) {
	s := newMenuSite(t)
	body, doc := s.page("clerk")
	for _, secret := range []string{"/invoice_rows", "private to billing", "Invoices of the customers"} {
		if strings.Contains(body, secret) {
			t.Errorf("the clerk's page holds %q, which only the accountant may see", secret)
		}
	}
	if strings.Contains(string(doc["menus"]), "invoice") {
		t.Errorf("the clerk's menus name the invoices: %s", doc["menus"])
	}
	if body, _ := s.page("accountant"); !strings.Contains(body, "/invoice_rows") || !strings.Contains(body, "private to billing") {
		t.Error("the accountant's page does not hold the invoices: the test above would pass for any menu")
	}
}

// The config of a request is a copy: two people asking at the same time, many times, each get their own menu and never a part of the other's
// (the test is run with the race detector).
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestTwoPeopleAskingTogetherNeverShareAMenu(t *testing.T) {
	s := newMenuSite(t)
	want := map[string][]string{
		"accountant": {"/invoice_rows", "/memo_rows", "/note_rows", "/order_rows", "/ui_appearances", "/ui_themes"},
		"clerk":      {"/memo_rows", "/note_rows", "/order_rows", "/ui_appearances", "/ui_themes"},
	}
	var wg sync.WaitGroup
	failures := make(chan string, 1000)
	for i := range 16 {
		who := []string{"accountant", "clerk"}[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				req, err := http.NewRequest("GET", s.srv.URL+"/app", nil)
				if err != nil {
					failures <- err.Error()
					return
				}
				req.Host = "localhost"
				req.Header.Set("Cookie", "__Host-z0_session="+who)
				for k, v := range navigation {
					req.Header.Set(k, v)
				}
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					failures <- err.Error()
					return
				}
				b, _ := io.ReadAll(res.Body)
				_ = res.Body.Close()
				m := configIn.FindStringSubmatch(string(b))
				var doc struct{ Menus []menuGroup }
				if res.StatusCode != 200 || m == nil || json.Unmarshal([]byte(m[1]), &doc) != nil || len(doc.Menus) != 1 {
					failures <- who + ": no menu in the page"
					return
				}
				var got []string
				for _, l := range doc.Menus[0].Links {
					got = append(got, l.Path)
				}
				if !slices.Equal(got, want[who]) {
					failures <- who + " got " + strings.Join(got, ",")
				}
			}
		}()
	}
	wg.Wait()
	close(failures)
	for f := range failures {
		t.Error(f)
	}
}

type menuGroup struct {
	Group string
	Links []menuLink
}
