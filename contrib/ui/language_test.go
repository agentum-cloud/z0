// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/text/language"

	"github.com/agentum-cloud/z0"
)

// z0 adds frame-ancestors 'none' beside the policy of the page, and a page of a person is never kept: both hold of the handler alone.
func TestThePageAddsItsPolicyBesideAnotherAndIsNeverCached(t *testing.T) {
	t.Parallel()
	u, err := New([]z0.Interface{UITheme{}}, WithSession(session()))
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	u.pages(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app/x", nil))
	policies := rec.Header().Values("Content-Security-Policy")
	if len(policies) != 2 || policies[0] != "frame-ancestors 'none'" || !strings.Contains(policies[1], "'nonce-") {
		t.Errorf("the policies are %q", policies)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control is %q", cc)
	}
}

// The language of the page is the best of the languages the application has text for, for what the browser asks; no language is written in
// the bundle, and English is the default only because it is the text the bundle ships.
func TestThePageIsInTheBestOfTheSupportedLanguagesAndEnglishByDefault(t *testing.T) {
	t.Parallel()
	u, err := New([]z0.Interface{UITheme{}}, WithSession(session()))
	if err != nil {
		t.Fatal(err)
	}
	pageIn := func(acceptLanguage string) string {
		req := httptest.NewRequest(http.MethodGet, "/app", nil)
		if acceptLanguage != "" {
			req.Header.Set("Accept-Language", acceptLanguage)
		}
		rec := httptest.NewRecorder()
		u.pages(nil).ServeHTTP(rec, req)
		body := rec.Body.String()
		start := strings.Index(body, `<html lang="`)
		if start < 0 {
			t.Fatalf("no <html lang>: %s", body)
		}
		lang := body[start+len(`<html lang="`) : start+len(`<html lang="`)+strings.Index(body[start+len(`<html lang="`):], `"`)]
		if rec.Header().Get("Content-Language") != lang || !strings.Contains(rec.Header().Get("Vary"), "Accept-Language") {
			t.Errorf("Content-Language %q, Vary %q, for lang %q", rec.Header().Get("Content-Language"), rec.Header().Get("Vary"), lang)
		}
		return lang
	}
	for header, want := range map[string]string{"": "en", "vi": "en", "fr-CA,fr;q=0.9": "en", "not a header;;": "en", "en-GB": "en"} {
		if got := pageIn(header); got != want {
			t.Errorf("with only English, Accept-Language %q gives %q; want %q", header, got, want)
		}
	}
	u.setLanguages(language.English, language.Vietnamese, language.French)
	for header, want := range map[string]string{
		"": "en", "vi": "vi", "vi-VN,vi;q=0.9,en;q=0.5": "vi", "fr-CA,en;q=0.5": "fr", "en;q=0.4,vi;q=0.9": "vi", "de": "en", "*": "en", "x;;": "en",
	} {
		if got := pageIn(header); got != want {
			t.Errorf("with English, Vietnamese and French, Accept-Language %q gives %q; want %q", header, got, want)
		}
	}
}
