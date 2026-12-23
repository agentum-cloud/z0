// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mcp

import "testing"

func TestTheAddressRule(t *testing.T) {
	t.Parallel()
	root, err := NewBase("http://LocalHost:80")
	if err != nil {
		t.Fatal(err)
	}
	api, err := NewBase("https://shop.example/api/")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		b    *Base
		href string
		want string // the URL to send, or "" when the href is refused
	}{
		{api, "/api/tickets", "https://shop.example/api/tickets"},
		{api, "/api/tickets/a1?x=1#f", "https://shop.example/api/tickets/a1?x=1"}, // the fragment is dropped
		{api, "/api", "https://shop.example/api"},
		{api, "", "https://shop.example/api/"}, // the entry
		{root, "/tickets", "http://localhost/tickets"},
		{api, "/api/@evil", "https://shop.example/api/@evil"}, // an @ in a path is a path
		{root, "/[::1]:80/x", "http://localhost/[::1]:80/x"},  // so is this
		{api, "http://evil/", ""},
		{api, "https://shop.example/api/x", ""}, // the absolute form is refused, even of this origin
		{api, "//evil/api/x", ""},
		{api, "///evil/api", ""},
		{api, "/\\evil/api", ""},
		{api, "\\\\evil\\api", ""},
		{api, "http://shop.example@evil/api/", ""},
		{api, "https:evil/api", ""},
		{api, "javascript:alert(1)", ""},
		{api, "/api/../admin", ""},
		{api, "/api/./x", ""},
		{api, "/api/%2e%2e/admin", ""},
		{api, "/api/..%2fadmin", ""},
		{api, "/api/%2E%2E%2Fadmin", ""},
		{api, "/api/x%5c..%5cadmin", ""},
		{api, "/api/x%00", ""},
		{api, "/apiary/x", ""}, // the prefix ends at a segment
		{api, "/admin", ""},
		{api, "/api/x\r\nHost: evil", ""},
		{api, "/api/x y", ""},
		{api, "/api/\u2215evil", ""}, // a division slash
	}
	for _, c := range cases {
		u, err := c.b.Resolve(c.href)
		switch {
		case c.want == "" && err == nil:
			t.Errorf("%q is accepted as %s", c.href, u)
		case c.want != "" && err != nil:
			t.Errorf("%q is refused: %v", c.href, err)
		case c.want != "" && u.String() != c.want:
			t.Errorf("%q becomes %s, want %s", c.href, u, c.want)
		}
	}
}

func TestTheBaseIsChecked(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "ftp://h/", "http://u:p@h/", "http://h/?q=1", "http://h/#f", "http:///x", "/relative", "h:80"} {
		if _, err := NewBase(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
	b, err := NewBase("HTTPS://Shop.Example:443/api")
	if err != nil || b.u.Host != "shop.example" || b.prefix != "/api/" {
		t.Errorf("%v %v", b, err)
	}
}
