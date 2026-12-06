// Command settings-approval serves the settings module under the policy engine: who writes, proposes, approves, confirms and reads a
// setting is data (policy/seed.json, the decision tables put in force at the first start), and so is the list of the keys that need approval.
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// The settings of the app. Which of them a client may not write directly is the row "needs-approval" of policy/seed.json: shop.api.page and
// shop.api.burst. Their value changes only by a proposal that a confirm applies once an approval of the version confirmed is counted.
var (
	page  = &z0.Setting[int]{Key: "shop.api.page", Default: 20, Min: 1, Max: 100, Live: true}
	burst = &z0.Setting[int]{Key: "shop.api.burst", Default: 5, Min: 1, Max: 50, Live: true}
	limit = &z0.Setting[int]{Key: "shop.api.max", Default: 50, Min: 1, Max: 500, Live: true}
	hosts = &z0.Setting[string]{Key: "shop.net.hosts", Default: "a", OneOf: []string{"a", "hosts-b-secret"}, Live: true, Redacted: true}
)

// scopes are the scopes the rows of policy/seed.json test.
var scopes = []string{"settings:read", "settings:update", "settings:reveal"}

// engine is the resources and the options of the policy: the first start puts the tables of policy/seed.json in force, beside those of the
// decisions themselves, which the owners manage.
func engine() ([]z0.Interface, []z0.Option, error) { return engineFrom("policy/seed.json") }

// engineFrom is the engine with the tables of the file seed: the test of a variation of the rows puts its own.
func engineFrom(seed string) ([]z0.Interface, []z0.Option, error) {
	tables, err := os.ReadFile(seed) // #nosec G304 -- "policy/seed.json" of the example, or the seed file its own test writes
	if err != nil {
		return nil, nil, err
	}
	return []z0.Interface{settings.Setting{}, settings.SettingApproval{}},
		[]z0.Option{z0.WithDecisionTables([]string{"alice", "bob"}, scopes...), z0.WithSeed(tables)}, nil
}

func main() {
	all, opts, err := engine()
	if err != nil {
		log.Fatal(err)
	}
	if os.Getenv("Z0_STORE") == "memory" {
		fmt.Fprintln(os.Stderr, "settings-approval: the policy is read from policy/seed.json at the first start, which the memory store does not run: use PostgreSQL (DATABASE_URL)")
		os.Exit(2)
	}
	z0.Run(all, options(opts)...)
}

// options is the engine, the settings module with the settings, and the trial login.
func options(engine []z0.Option) []z0.Option {
	return append(append(engine, settings.Options()...), z0.WithSettings(page, burst, limit, hosts), z0.WithAuth(audience, trialVerify, "https://idp.invalid"))
}
