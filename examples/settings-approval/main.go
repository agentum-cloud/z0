// Command settings-approval serves the settings module under the policy engine: who reads and writes a setting, who asks for an approval and
// who votes is data (policy/seed.json, the decision tables put in force at the first start), and so is the list of the keys that need approval.
package main

import (
	"encoding/hex"
	"log"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// The settings of the app. Which of them a client may not write directly is the row "needs-approval" of policy/seed.json: shop.api.page and
// shop.api.burst, and core's z0.data.keep_for and z0.data.erase_after, which are as strong as a delete and an erase (a retention window makes the
// pass delete and erase every record past it). A write of them is an ordinary request that cites an approval_request (the header Approval-Request)
// which another person voted on.
var (
	page  = &z0.Setting[int]{Key: "shop.api.page", Default: 20, Min: 1, Max: 100, Live: true}
	burst = &z0.Setting[int]{Key: "shop.api.burst", Default: 5, Min: 1, Max: 50, Live: true}
	limit = &z0.Setting[int]{Key: "shop.api.max", Default: 50, Min: 1, Max: 500, Live: true}
	hosts = &z0.Setting[string]{Key: "shop.net.hosts", Default: "a", OneOf: []string{"a", "hosts-b-secret"}, Live: true, Redacted: true}
)

// engine is the resources and the options of the policy: the first start puts the tables of policy/seed.json in force, beside those of the
// decisions themselves, which the owners manage.
func engine() ([]z0.Interface, []z0.Option, error) { return engineFrom("policy/seed.json") }

// engineFrom is the engine with the tables of the file seed: the test of a variation of the rows puts its own.
func engineFrom(seed string) ([]z0.Interface, []z0.Option, error) {
	tables, err := os.ReadFile(seed) // #nosec G304 -- "policy/seed.json" of the example, or the seed file its own test writes
	if err != nil {
		return nil, nil, err
	}
	return nil, []z0.Option{z0.WithSeed(tables)}, nil
}

func main() {
	all, opts, err := engine()
	if err != nil {
		log.Fatal(err)
	}
	z0.Run(all, options(opts)...)
}

// options is the engine, the settings module, the app's own plugin "shop" with the settings, the key encryption key, and the trial login.
func options(engine []z0.Option) []z0.Option {
	_, shop := z0.WithPlugin(z0.Plugin{Name: "shop", Settings: []z0.AnySetting{page, burst, limit, hosts}})
	return append(append(engine, settings.Plugin(), shop, z0.WithAuth(audience, trialVerify, "https://idp.invalid")), kek()...)
}

// kek is the key encryption key of the app, 64 hex digits in SHOP_KEK: an approval request of the Redacted shop.net.hosts keeps a sealed
// digest of its value, so an app that serves the settings resource needs one. Keep it out of git (an .env file in development, the platform's
// secret manager in production). With none, kek gives no option: migrate and ddl, which seal nothing, run, and the start of serve is refused,
// naming the resource that needs one. A value that is not 64 hex digits is refused by every command.
func kek() []z0.Option {
	v := os.Getenv("SHOP_KEK")
	if v == "" {
		return nil
	}
	k, _ := hex.DecodeString(v) // a value that is no hex is short of 32 bytes: WithKeyEncryptionKey refuses it
	return []z0.Option{z0.WithKeyEncryptionKey(k)}
}
