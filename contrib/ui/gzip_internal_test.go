// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"net/http/httptest"
	"testing"
)

func TestGzipIsForWhoSaysSo(t *testing.T) {
	t.Parallel()
	for said, want := range map[string]bool{
		"": false, "gzip": true, "GZIP": true, "x-gzip": true, "br, gzip;q=0.5": true, "gzip;q=0": false, "gzip; q=0.0": false, "gzip;Q=0": false, "gzip;q=1.0": true,
		"br": false, "identity": false, "*": true, "*;q=0": false, "gzip;q=0, *": false, "*, gzip;q=0": false, "gzip;q=none": false, "gzipped": false, "deflate , gzip": true,
	} {
		r := httptest.NewRequest("GET", "/", nil)
		if said != "" {
			r.Header.Set("Accept-Encoding", said)
		}
		if got := takesGzip(r); got != want {
			t.Errorf("Accept-Encoding %q: gzip is %v; want %v", said, got, want)
		}
	}
	two := httptest.NewRequest("GET", "/", nil)
	two.Header["Accept-Encoding"] = []string{"br", "gzip"}
	if !takesGzip(two) {
		t.Error("a second line of the header is not read")
	}
}

// The mark of an application is the one its menu has (web/src/shell/menu.ts).
func TestTheInitialsAreThoseOfTheMenu(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{"Northwind Orders": "NO", "orders": "O", "Purchase and sales": "PS", "đại lý hoa sen": "ĐS", "ops@example.com": "O", "my-app_v2": "MV", " ": "", "\x01Acme \ufffeTools": "AT", "\x01": "", "\xff\xfeA": "\ufffd", "\u202eAcme": "A", "Øre 24": "Ø2"} {
		if got := initials(name); got != want {
			t.Errorf("initials(%q) = %q; want %q", name, got, want)
		}
	}
}
