package z0

import (
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

func TestTheExplorerIsServedWhenAskedFor(t *testing.T) {
	with, err := Handler([]model.Resource{order}, NewMemoryStore(order), WithExplorer())
	if err != nil {
		t.Fatal(err)
	}
	w := call(with, "GET", "/_explorer", "")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Body.String(), "z0 explorer") {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Content-Type"))
	}
	without, _ := Handler([]model.Resource{order}, NewMemoryStore(order))
	if w := call(without, "GET", "/_explorer", ""); w.Code != 404 {
		t.Errorf("without the option: %d", w.Code)
	}
	if w := call(with, "POST", "/_explorer", "{}"); w.Code != 405 {
		t.Errorf("a post to the page: %d", w.Code)
	}
	// the page is where the service is: under a prefix it is at the prefix, and a resource is not hidden by it
	under := http.StripPrefix("/api", with)
	if w := call(under, "GET", "/api/_explorer", ""); w.Code != 200 {
		t.Errorf("under a prefix: %d", w.Code)
	}
}
