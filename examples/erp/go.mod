module github.com/agentum-cloud/z0/examples/erp

go 1.27.5

require (
	github.com/agentum-cloud/z0 v0.13.0
	github.com/agentum-cloud/z0/contrib/audit v0.13.0
	github.com/agentum-cloud/z0/contrib/identity v0.13.0
	github.com/agentum-cloud/z0/contrib/mail v0.13.0
	github.com/agentum-cloud/z0/contrib/settings v0.13.0
	github.com/agentum-cloud/z0/contrib/ui v0.13.0
	github.com/jackc/pgx/v5 v5.13.0
)

require (
	ariga.io/atlas v1.4.0 // indirect
	github.com/agext/levenshtein v1.2.1 // indirect
	github.com/apparentlymart/go-textseg/v13 v13.0.0 // indirect
	github.com/apparentlymart/go-textseg/v15 v15.0.0 // indirect
	github.com/bmatcuk/doublestar v1.3.4 // indirect
	github.com/go-openapi/inflect v0.19.0 // indirect
	github.com/google/go-cmp v0.7.0 // indirect
	github.com/google/jsonschema-go v0.4.3 // indirect
	github.com/hashicorp/hcl/v2 v2.13.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	github.com/mitchellh/go-wordwrap v0.0.0-20150314170334-ad45545899c7 // indirect
	github.com/modelcontextprotocol/go-sdk v1.8.0 // indirect
	github.com/segmentio/asm v1.1.3 // indirect
	github.com/segmentio/encoding v0.5.4 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	github.com/zclconf/go-cty v1.14.4 // indirect
	github.com/zclconf/go-cty-yaml v1.1.0 // indirect
	golang.org/x/crypto v0.60.0 // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/oauth2 v0.36.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	golang.org/x/time v0.15.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

// z0 is not published yet: the example builds against this checkout. Drop the lines when z0 has a tagged version.
replace github.com/agentum-cloud/z0 => ../..

replace github.com/agentum-cloud/z0/contrib/identity => ../../contrib/identity

replace github.com/agentum-cloud/z0/contrib/audit => ../../contrib/audit

replace github.com/agentum-cloud/z0/contrib/mail => ../../contrib/mail

replace github.com/agentum-cloud/z0/contrib/settings => ../../contrib/settings

replace github.com/agentum-cloud/z0/contrib/ui => ../../contrib/ui
