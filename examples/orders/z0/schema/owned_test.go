package schema

import (
	"context"
	"reflect"
	"testing"

	"github.com/agentum-cloud/z0"
)

// TestOwnedAllowsNoUserOnlyForAPersonWhileDevNoLogin: the rule is the one z0 init writes (cmd/z0 keeps the files equal), so its behaviour
// is that of every new app: a signed-in user is scoped to their own records, a request with no user passes while devNoLogin is true,
// and a visitor (z0.WithAnonymous) never does.
func TestOwnedAllowsNoUserOnlyForAPersonWhileDevNoLogin(t *testing.T) {
	rule := Owned{}.Policy()
	for _, c := range []struct {
		name string
		req  z0.Request
		want z0.Decision
	}{
		{"no user", z0.Request{}, z0.Allow()},
		{"a visitor", z0.Request{Anonymous: true}, z0.Deny()},
		{"the system", z0.Request{Kind: z0.KindSystem}, z0.Deny()},
		{"a user", z0.Request{Actor: "alice"}, z0.Allow(z0.Eq("created_by", "alice"))},
	} {
		d, err := rule(context.Background(), nil, c.req)
		if err != nil || !reflect.DeepEqual(d, c.want) {
			t.Errorf("%s: %+v, want %+v (%v)", c.name, d, c.want, err)
		}
	}
}
