module github.com/agentum-cloud/z0/internal/z0vet

go 1.27.5

require (
	github.com/agentum-cloud/z0 v0.14.1
	golang.org/x/tools v0.52.0
)

require (
	golang.org/x/mod v0.42.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
)

// A development tool of this repository, not code of the library: it is a module of its own so that z0's go.mod and THIRD_PARTY.md
// do not take golang.org/x/tools. It reads the layer table of the root module from this checkout.
replace github.com/agentum-cloud/z0 => ../..
