package z0

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

func TestTheExplorerIsServedWhenAskedFor(t *testing.T) {
	with, err := Handler([]model.Resource{ticket}, NewMemoryStore(ticket), WithExplorer())
	if err != nil {
		t.Fatal(err)
	}
	w := call(with, "GET", "/_explorer", "", nil)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Body.String(), "z0 explorer") {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w := call(ticketServer(t), "GET", "/_explorer", "", nil); w.Code != 404 {
		t.Errorf("without the option: %d", w.Code)
	}
	if w := call(with, "POST", "/_explorer", "{}", nil); w.Code != 405 {
		t.Errorf("a post to the page: %d", w.Code)
	}
	// the page is where the service is: under a prefix it is at the prefix, and a resource is not hidden by it
	under := http.StripPrefix("/api", with)
	if w := call(under, "GET", "/api/_explorer", "", nil); w.Code != 200 {
		t.Errorf("under a prefix: %d", w.Code)
	}
}

// TestTheExplorerCannotBeMadeToRunWhatTheServerSends: the page puts every value on the
// page as text, runs only its own script, and reaches only its own origin.
func TestTheExplorerCannotBeMadeToRunWhatTheServerSends(t *testing.T) {
	h, _ := Handler([]model.Resource{ticket}, NewMemoryStore(ticket), WithExplorer())
	w := call(h, "GET", "/_explorer", "", nil)
	csp := w.Header().Get("Content-Security-Policy")
	page := w.Body.String()
	for kind, re := range inlineBlocks {
		blocks := re.FindAllStringSubmatch(page, -1)
		if len(blocks) != 1 {
			t.Fatalf("%d %s blocks, want one", len(blocks), kind)
		}
		sum := sha256.Sum256([]byte(blocks[0][1]))
		if want := kind + "-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"; !strings.Contains(csp, want) {
			t.Errorf("the hash of the %s block is not %s in %s", kind, want, csp)
		}
	}
	for _, want := range []string{"default-src 'none'", "connect-src 'self'", "base-uri 'none'", "form-action 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP lacks %s: %s", want, csp)
		}
	}
	if strings.Contains(csp, "unsafe") || strings.Contains(csp, "*") {
		t.Errorf("CSP is too open: %s", csp)
	}
	for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer"} {
		if w.Header().Get(k) != v {
			t.Errorf("%s: %q", k, w.Header().Get(k))
		}
	}
	// no way to turn text into markup or code, whatever a record holds
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "setTimeout(\"", "javascript:", "srcdoc"} {
		if strings.Contains(page, bad) {
			t.Errorf("the page has %q", bad)
		}
	}
	// it reads documents and holds no resource: nothing of the declaration is in it
	for _, name := range []string{"ticket", "tickets", "order", "orders", "product", "products", "priority", "reporter", "points"} {
		if regexp.MustCompile(`(?i)\b` + name + `\b`).MatchString(page) {
			t.Errorf("the page names %q", name)
		}
	}
	// nothing is loaded from elsewhere
	for _, bad := range []string{"<link", "<img", "<iframe", "<script src", "src=", "http://", "https://", "@import", "url("} {
		if strings.Contains(page, bad) {
			t.Errorf("the page loads or names %q", bad)
		}
	}
}
