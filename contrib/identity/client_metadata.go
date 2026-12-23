// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"

	"github.com/agentum-cloud/z0"
)

// ClientMetadata is the resource of the cache of the Client ID Metadata Documents (CIMD, the table client_metadata): what the provider read from the
// document of a client whose client_id is an https address, kept for the time its cache headers allow within the settings' bounds. The module
// writes the cache itself, through core as its handler (the fetch is a create, the refresh an update, a failure a patch: each judged by the rows for
// $request.handler = identity, with its outbox row), and the API reads it and ends one: the delete is an eviction. Every other write is the module's
// alone (metadataOnly), and no row comes back (NoRestore). An evicted row is no longer served, so the next /authorize fetches the document again as a
// new row; the evicted one stays, soft-deleted, as the record of the last redirect addresses and scopes the consents were given to, which the
// returning document is compared with in the transaction that creates it (a changed document ends the consents). The cache's garbage, a row past its
// use nothing stands on, is erased at once by the prune and by a full cache (a DELETE of the module's: deadDocuments, oldestDocument); core's
// retention erases an evicted row (erase_after@client_metadata) when the rows let the module. The requester (the digest of the key of the
// address that caused the fetch, keyOf) is a Digest the module sets: no answer, event or audit row holds it. It pseudonymises the address and does no
// more: a plain SHA-256, not keyed, of a key drawn from a small space (2^32 IPv4 addresses, the /64 of an IPv6 one), so a reader of the column or a
// dump finds the address by trying every candidate. Who reads and who evicts is for the rows of the policy.
type ClientMetadata struct {
	z0.Schema
	scopeLen int // as Token's: a document that asks no scope holds every declared one, so the bound of `scopes` is never below their length
}

// Plural: the resource is the cache of many documents, and "metadata" has no plural.
func (ClientMetadata) Plural() string { return "client_metadata" }

// Fields of a cache row: url is the client_id of the document. Every other member is the module's (its fetch writes it, and no write of the API
// reaches it: metadataOnly), so the columns keep the NOT NULL the cache has always had.
func (c ClientMetadata) Fields() []z0.Field {
	return []z0.Field{
		z0.String("url").MaxLen(255).Unique().Immutable().Comment("The address of the document: the client_id of the client, as a Client Identifier URL."),
		z0.String("name").MaxLen(100).Comment("What the consent page calls the client: the client_name of the document."),
		z0.JSON("redirect_uris").Comment("The redirect addresses of the document as last accepted: a document that returns is compared with them."),
		z0.JSON("post_logout_redirect_uris").Comment("The addresses a logout the client asked for may return to, as last accepted."),
		z0.String("scopes").MaxLen(listMax(c.scopeLen)).Comment("The scopes of the document as last accepted, separated by spaces."),
		z0.Time("fetched_at").Comment("When the document was fetched last: the last use of the row."),
		z0.Time("expires_at").Comment("When the cache ends the use without a fetch."),
		z0.Time("stale_until").Comment("When the row stops being served at all (a document that cannot be fetched is used until then)."),
		z0.Time("failed_at").Optional().Comment("When the last fetch failed for a reason of the server of the document; none when it succeeded."),
		z0.String("backchannel_logout_uri").MaxLen(maxLogoutURI).Optional().Comment("The backchannel_logout_uri of the document as last accepted: where a logout token of the client is posted."),
		z0.String("requester").Digest("").HookSet().Comment("The SHA-256, in hex, of the key of the address (an IPv4 address, an IPv6 /64) whose request caused the fetch: the limit on the rows one address may have. It pseudonymises the address: not keyed, it is reversed by trying every address."),
	}
}

// Indexes: the prune reads the rows by the end of their use, and the limit on a requester counts its rows. url is unique among the rows that are not
// deleted (its field's Unique: a deleted row holds no value), so an address has one live row beside the evicted ones.
func (ClientMetadata) Indexes() []z0.Index {
	return []z0.Index{z0.Fields("stale_until"), z0.Fields("requester")}
}

// NoRestore: an evicted row never comes back, whoever the rows let: the document that returns is a new row (the evicted one is the record it is
// compared with).
func (ClientMetadata) NoRestore() bool { return true }

// requesterKey is the context key under which the module's fetch gives the Hook the requester of the row it creates: the digest of the key of the
// address. Only the module sets it; a refresh of a live row keeps its own.
type requesterKey struct{}

// Hook sets requester, the module's HookSet member, on the module's own create of a row (requesterKey). It refuses nothing: every write but the delete
// is the module's handler's alone (metadataOnly), whatever the rows say.
func (ClientMetadata) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if who, ok := ctx.Value(requesterKey{}).(string); ok && req.Handler == handlerName && req.Op == z0.OpCreate {
			rec["requester"] = who
		}
		return nil
	}
}

// metadataOnly are the writes of a cache row the module's handler alone makes (z0.Handler.Only): the create (a fetch), the update and the patch (a
// refresh, a failure, a document gone bad) and the erase, which would remove the record of the last redirect addresses and scopes the consents were
// given to. A row of the app that admits them, allow-all included, admits none; the eviction (the delete) stays with the rows.
// Law: ModuleWrite.only_write_by_handler
var metadataOnly = []z0.Need{
	{Resource: "client_metadata", Op: z0.OpCreate}, {Resource: "client_metadata", Op: z0.OpUpdate}, {Resource: "client_metadata", Op: z0.OpPatch},
	{Resource: "client_metadata", Op: z0.OpErase},
}

// metadataNeeds are the handler's own writes of the cache through core, each of which the app's rows must admit for $request.handler = identity (the
// start of a provider's app refuses naming the missing one): the claimed writes above but the erase (core's retention makes it, when a row lets it;
// the cache's garbage is the module's own DELETE, which no row judges).
var metadataNeeds = []z0.Need{
	{Resource: "client_metadata", Op: z0.OpCreate}, {Resource: "client_metadata", Op: z0.OpUpdate}, {Resource: "client_metadata", Op: z0.OpPatch},
}
