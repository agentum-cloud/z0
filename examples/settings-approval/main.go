// Command settings-approval serves the settings module under the policy engine: who proposes, confirms and reads a setting is data
// (policy/seed.json, put in force at the first start), and the list of the high-impact keys is a member of that data.
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// The settings of the app. Under the engine the document in force lists the keys a person must confirm (high_impact) and may only ADD to the
// Go flag HighImpact: shop.api.page is high impact because policy/seed.json says so, shop.api.burst because its declaration does (the document
// does not list it, and cannot lower it).
var (
	page  = &z0.Setting[int]{Key: "shop.api.page", Default: 20, Min: 1, Max: 100, Live: true}
	burst = &z0.Setting[int]{Key: "shop.api.burst", Default: 5, Min: 1, Max: 50, Live: true, HighImpact: true}
	limit = &z0.Setting[int]{Key: "shop.api.max", Default: 50, Min: 1, Max: 500, Live: true}
	hosts = &z0.Setting[string]{Key: "shop.net.hosts", Default: "a", OneOf: []string{"a", "hosts-b-secret"}, Live: true, Redacted: true}
)

// keys are the keys the document may list: a typo in high_impact would leave a key not high impact, so the catalogue checks them.
var keys = []string{"settings.confirm.separate_person", "shop.api.page", "shop.api.burst", "shop.api.max", "shop.net.hosts"}

// scopes are the scopes the rows of the template z0/settings-approval test.
var scopes = []string{"settings:read", "settings:update", "settings:reveal"}

func schemas() ([]z0.Interface, error) {
	return policy.Schemas([]z0.Interface{settings.Setting{}}, policy.WithScopes(scopes...), policy.WithSettingKeys(keys...))
}

func main() {
	all, err := schemas()
	if err != nil {
		log.Fatal(err)
	}
	if os.Getenv("Z0_STORE") == "memory" {
		fmt.Fprintln(os.Stderr, "settings-approval: the policy is read from policy/seed.json at the first start, which the memory store does not run: use PostgreSQL (DATABASE_URL)")
		os.Exit(2)
	}
	z0.Run(all, options()...)
}

// options is the engine, the settings module with the three settings, and the trial login.
func options() []z0.Option {
	return append(append(policy.Options(policy.WithPopulation(people)), settings.Options()...), z0.WithSettings(page, burst, limit, hosts), z0.WithAuth(audience, trialVerify, "https://idp.invalid"))
}
