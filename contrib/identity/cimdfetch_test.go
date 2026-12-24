// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Spec CIMD-36, MCP-auth-sec-18, ASVS V1.3.6: the address a document is fetched from is checked after the name is resolved.
func TestForbiddenAddresses_Spec_CIMD36(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		"127.0.0.1", "127.255.255.254", "::1", "::ffff:127.0.0.1", "::ffff:7f00:1", "::ffff:10.0.0.1", "::127.0.0.1", "0.0.0.0", "::", "169.254.169.254", "fe80::1", "fe80::1%eth0",
		"10.0.0.1", "172.16.0.1", "172.31.255.255", "192.168.1.1", "fc00::1", "fd12:3456::1", "100.64.0.1", "100.127.255.255", "64:ff9b::7f00:1", "64:ff9b::8.8.8.8",
		"64:ff9b:1::1", "224.0.0.1", "ff02::1", "255.255.255.255", "240.0.0.1", "192.0.0.1", "192.0.2.1", "198.18.0.1", "198.51.100.1", "203.0.113.1", "2001:db8::1", "2002:7f00:1::1",
		"2001::1", "100::1", "::2", "fec0::1", "1::1",
		// the rest of the IANA special-purpose registries (CIMD 10.7): the globally reachable entries too, and the ends of the ranges
		"192.31.196.1", "192.31.196.255", "192.52.193.1", "192.175.48.1", "192.175.48.255", "192.0.0.9", "192.0.0.170", "192.88.99.2",
		"2620:4f:8000::1", "2620:4f:8000:ffff::1", "3fff::1", "3fff:fff:ffff:ffff::1", "5f00::1", "2001:1::1", "2001:3::1", "2001:4:112::1", "2001:20::1", "2001:30::1", "4000::1",
	} {
		a, err := netip.ParseAddr(s)
		if err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		if !forbidden(a) {
			t.Errorf("%s is allowed", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "93.184.216.34", "172.32.0.1", "100.128.0.1", "2606:4700:4700::1111", "2a00:1450:4001::1", "::ffff:8.8.8.8",
		"192.31.195.255", "192.31.197.1", "192.52.192.1", "192.52.194.1", "192.175.47.1", "192.175.49.1", "2620:4f:8001::1", "3fff:1000::1", "2001:200::1"} {
		if forbidden(netip.MustParseAddr(s)) {
			t.Errorf("%s is refused", s)
		}
	}
}

// Spec CIMD-1..7: the shape of a Client Identifier URL.
func TestClientURLShape_Spec_CIMD1to7(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"https://a.example/c.json", "https://a.example/x/y", "https://A.example/c.json", "https://a.example:443/c.json", "https://a.example/c.json%2f", "https://xn--gthub-4cf.example.com/c.json", "https://a.example/caf\u00e9.json"} {
		if err := checkClientURL(s, "443"); err != nil {
			t.Errorf("%s refused: %v", s, err)
		}
	}
	for _, s := range []string{"", "http://a.example/c.json", "HTTPS://a.example/c.json", "https://a@b.example/c.json", "https://a:b@b.example/c.json", "https://b.example", "https://b.example/",
		"https://b.example/x/../c.json", "https://b.example/x/%2e%2e/c.json", "https://b.example/%2E/c.json", "https://b.example/./c", "https://b.example/c.json?x=1", "https://b.example/c.json?", "https://b.example/c.json#f",
		"https://b.example:8443/c.json", "https://127.0.0.1/c.json", "https://[::1]/c.json", "https://[::ffff:127.0.0.1]/c.json", "https://2130706433/c.json", "https://0x7f.1/c.json", "https://127.1/c.json", "https://a.example.1/c.json", "https://b.example./c.json", "https://b.example/c json",
		"https://b.example/a\\b", "https:///c.json", "https://b.example/%zz", "javascript:alert(1)", "file:///etc/passwd", "https://b.example/" + strings.Repeat("a", 260), " https://b.example/c.json",
		"https://g\u0456thub.example.com/c.json", "https://\u0430pple.com/x", "https://b.example\u2024com/c.json", "https://\uff41.example/c.json", "https://b.\u00e9xample/c.json", "https://b\u0430.example:443/c.json"} {
		if checkClientURL(s, "443") == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestCacheControl(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]cacheDirectives{
		"max-age=600":               {maxAge: 600 * time.Second, hasAge: true},
		"public, MAX-AGE=60":        {maxAge: time.Minute, hasAge: true},
		"no-store":                  {noStore: true},
		"no-cache, max-age=10":      {noStore: true, maxAge: 10 * time.Second, hasAge: true},
		"max-age=-1":                {},
		"max-age=99999999999999999": {},
		"":                          {},
		`max-age="30"`:              {maxAge: 30 * time.Second, hasAge: true},
		"s-maxage=30, max-age=junk": {},
	} {
		if got := parseCacheControl(in); got != want {
			t.Errorf("%q: %+v, want %+v", in, got, want)
		}
	}
}

// docServer is a TLS server at 127.0.0.1 and a fetcher that reaches it as example.com:<port> with the rules of the address check lifted (the
// loopback is where the test server is).
func docServer(t *testing.T, h http.HandlerFunc) (*fetcher, string) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	AtEnd(t, srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	f := &fetcher{
		lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
		dialOK:  func(netip.Addr, string) bool { return true },
		tlsConf: &tls.Config{RootCAs: pool},
		port:    "443",
	}
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	return f, "https://example.com:" + port + "/doc.json"
}

func TestFetchReturnsTheDocumentAndSendsNothingAbouttheOperator_Spec_CIMD22(t *testing.T) {
	t.Parallel()
	var got http.Header
	var hits atomic.Int32
	f, u := docServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		got = r.Header.Clone()
		http.SetCookie(w, &http.Cookie{Name: "s", Value: "1"})
		w.Header().Set("Cache-Control", "max-age=120")
		_, _ = w.Write([]byte(`{"a":1}`))
	})
	for range 2 {
		body, cd, err := f.get(t.Context(), u)
		if err != nil || string(body) != `{"a":1}` || cd.maxAge != 2*time.Minute || !cd.hasAge {
			t.Fatalf("%s %+v %v", body, cd, err)
		}
	}
	if got.Get("Accept") != "application/json" {
		t.Errorf("Accept %q", got.Get("Accept"))
	}
	if ua := got.Get("User-Agent"); !strings.HasPrefix(ua, "z0-identity") || strings.ContainsAny(ua, "@") {
		t.Errorf("User-Agent %q", ua)
	}
	for _, h := range []string{"Cookie", "Authorization", "Proxy-Authorization", "Referer"} {
		if got.Get(h) != "" {
			t.Errorf("the request carries %s", h)
		}
	}
}

// Spec CIMD-9, CIMD-24, CIMD-28: only a 200 is a document; a redirect is not followed; a failure of the server is transient, a refusal is terminal.
func TestFetchStatusesAndRedirects_Spec_CIMD9_24_28(t *testing.T) {
	t.Parallel()
	var target atomic.Int32
	status := 200
	f, u := docServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/target" {
			target.Add(1)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if status >= 300 && status < 400 {
			w.Header().Set("Location", "/target")
		}
		w.WriteHeader(status)
	})
	for _, c := range []struct {
		status    int
		transient bool
	}{{201, false}, {203, false}, {204, false}, {301, false}, {302, false}, {307, false}, {304, false}, {400, false}, {401, false}, {404, false}, {410, false}, {429, true}, {500, true}, {503, true}} {
		status = c.status
		_, _, err := f.get(t.Context(), u)
		if err == nil || isTransient(err) != c.transient {
			t.Errorf("status %d: %v (transient %v)", c.status, err, isTransient(err))
		}
	}
	if target.Load() != 0 {
		t.Error("a redirect was followed")
	}
}

// Spec CIMD-39, ASVS V4.2.5: at most 5 KB are read, in the time given.
func TestFetchSizeAndTimeLimits_Spec_CIMD39(t *testing.T) {
	t.Parallel()
	size := 0
	f, u := docServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(strings.Repeat("x", size))) })
	for n, ok := range map[int]bool{maxDocBytes: true, maxDocBytes + 1: false, 1 << 20: false} {
		size = n
		body, _, err := f.get(t.Context(), u)
		if (err == nil) != ok || (ok && len(body) != n) {
			t.Errorf("%d bytes: %v", n, err)
		}
		if !ok && isTransient(err) {
			t.Errorf("%d bytes: a document that is too long is a terminal failure", n)
		}
	}
	// the slow-loris: one byte at a time, far inside the size limit. The fetcher gave up in time when the server never reached its last byte:
	// that does not depend on how late the machine is, where a bound on the elapsed time does.
	var finished atomic.Bool
	slow, su := docServer(t, func(w http.ResponseWriter, r *http.Request) {
		for range 100 {
			if _, err := w.Write([]byte("x")); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-time.After(50 * time.Millisecond):
			case <-r.Context().Done():
				panic(http.ErrAbortHandler) // a plain return ends the body well, and the fetcher that is leaving may still read that end
			}
		}
		finished.Store(true)
	})
	slow.timeout = 300 * time.Millisecond
	_, _, err := slow.get(t.Context(), su)
	if err == nil || !isTransient(err) || finished.Load() {
		t.Fatalf("a server that drips: %v (the server sent all its bytes: %v)", err, finished.Load())
	}
	// the header of an answer is bounded too
	big, bu := docServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Big", strings.Repeat("a", 64<<10))
		_, _ = w.Write([]byte("{}"))
	})
	if _, _, err := big.get(t.Context(), bu); err == nil {
		t.Error("a 64 KB header was read")
	}
}

// Spec CIMD-36, MCP-auth-sec-18: a name that resolves to a forbidden address is never connected to, whether the answer is one address, a mixed
// answer, a mapped form, or a name that changes its answer between the check and the connection.
func TestFetchNeverConnectsToAForbiddenAddress_Spec_CIMD36(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1); _, _ = w.Write([]byte("{}")) }))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	real := newFetcher()
	real.tlsConf = &tls.Config{RootCAs: pool} // the server is trusted: only the address rules stand between the fetcher and it
	for name, ips := range map[string][]string{
		"loopback": {"127.0.0.1"}, "mapped": {"::ffff:127.0.0.1"}, "mixed": {"93.184.216.34", "127.0.0.1"}, "mixed other way": {"127.0.0.1", "93.184.216.34"},
		"metadata": {"169.254.169.254"}, "cgnat": {"100.64.0.1"}, "nat64": {"64:ff9b::7f00:1"}, "private": {"10.1.2.3"}, "unspecified": {"0.0.0.0"}, "v6 loopback": {"::1"},
	} {
		f := *real
		f.lookup = func(context.Context, string) ([]netip.Addr, error) {
			var as []netip.Addr
			for _, s := range ips {
				as = append(as, netip.MustParseAddr(s))
			}
			return as, nil
		}
		f.dialOK = func(a netip.Addr, _ string) bool { return !forbidden(a) } // the port of the test server is not 443: only the address rule is under test here
		if _, _, err := f.get(t.Context(), "https://example.com:"+port+"/doc.json"); err == nil {
			t.Errorf("%s: fetched", name)
		}
	}
	// the port: the production rule allows 443 only
	if real.dialOK(netip.MustParseAddr("93.184.216.34"), "8443") || !real.dialOK(netip.MustParseAddr("93.184.216.34"), "443") {
		t.Error("the port rule")
	}
	// a rebinding name: the answer passes the check of the lookup and is another at the connect (the dialer's own check sees it)
	var calls atomic.Int32
	f := *real
	f.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	f.dialOK = func(a netip.Addr, _ string) bool { return calls.Add(1) == 1 || !forbidden(a) }
	if _, _, err := f.get(t.Context(), "https://example.com:"+port+"/doc.json"); err == nil {
		t.Error("a name that changed its answer was connected to")
	}
	// the address literal of the test server, with the production rules
	if _, _, err := real.get(t.Context(), "https://127.0.0.1:"+port+"/doc.json"); err == nil {
		t.Error("the loopback was fetched")
	}
	if hits.Load() != 0 {
		t.Errorf("the forbidden address was reached %d times", hits.Load())
	}
}

// No proxy of the environment is used: it would carry the request to an address the check never saw. (net/http reads the environment once
// per process, so the transport itself is what a test can hold.)
func TestFetchUsesNoProxyNoCookieJarAndNoRedirect(t *testing.T) {
	t.Parallel()
	c := newFetcher().client()
	if tr, ok := c.Transport.(*http.Transport); !ok || tr.Proxy != nil || !tr.DisableKeepAlives {
		t.Error("the transport may use a proxy")
	}
	if c.Jar != nil || c.Timeout == 0 || c.Timeout > 10*time.Second {
		t.Error("a cookie jar or no time limit")
	}
}
