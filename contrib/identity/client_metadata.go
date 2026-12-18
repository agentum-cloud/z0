// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import "github.com/agentum-cloud/z0"

// ClientMetadata is the resource of the cache of the Client ID Metadata Documents (CIMD, the table client_metadata): what the provider read from the
// document of a client whose client_id is an https address, kept for the time its cache headers allow within the settings' bounds. The module
// writes the cache itself, by SQL (a cache row is no record anybody edits: the fetch, the refresh and the prune are the only writers), and the API
// reads it and ends one: the delete is an eviction. An evicted row is no longer served, so the next /authorize fetches the document again; the row
// stays, soft-deleted, as the record of the last redirect addresses and scopes the consents were given to, which a document that returns is compared
// with like any refetch (a changed document ends the consents). The prune deletes a row nothing stands on. The requester (the digest of the key of the
// address that caused the fetch, keyOf) is a Digest the module sets: no answer, event or audit row holds it. It pseudonymises the address and does no
// more: a plain SHA-256, not keyed, of a key drawn from a small space (2^32 IPv4 addresses, the /64 of an IPv6 one), so a reader of the column or a
// dump finds the address by trying every candidate. Who reads and who evicts is for the rows of the policy.
type ClientMetadata struct{ z0.Schema }

// Plural: the resource is the cache of many documents, and "metadata" has no plural.
func (ClientMetadata) Plural() string { return "client_metadata" }

// Fields of a cache row: url is the client_id of the document. Every other member is the module's (its fetch writes it by SQL, and no write of the API
// reaches it: metadataOnly and Immutable), so the columns keep the NOT NULL the cache has always had.
func (ClientMetadata) Fields() []z0.Field {
	return []z0.Field{
		z0.String("url").MaxLen(255).Unique().Immutable().Comment("The address of the document: the client_id of the client, as a Client Identifier URL."),
		z0.String("name").MaxLen(100).Comment("What the consent page calls the client: the client_name of the document."),
		z0.JSON("redirect_uris").Comment("The redirect addresses of the document as last accepted: a document that returns is compared with them."),
		z0.JSON("post_logout_redirect_uris").Comment("The addresses a logout the client asked for may return to, as last accepted."),
		z0.String("scopes").MaxLen(2000).Comment("The scopes of the document as last accepted, separated by spaces."),
		z0.Time("fetched_at").Comment("When the document was fetched last: the last use of the row."),
		z0.Time("expires_at").Comment("When the cache ends the use without a fetch."),
		z0.Time("stale_until").Comment("When the row stops being served at all (a document that cannot be fetched is used until then)."),
		z0.Time("failed_at").Optional().Comment("When the last fetch failed for a reason of the server of the document; none when it succeeded."),
		z0.String("backchannel_logout_uri").MaxLen(maxLogoutURI).Optional().Comment("The backchannel_logout_uri of the document as last accepted: where a logout token of the client is posted."),
		z0.String("requester").Digest("").HookSet().Comment("The SHA-256, in hex, of the key of the address (an IPv4 address, an IPv6 /64) whose request caused the fetch: the limit on the rows one address may have. It pseudonymises the address: not keyed, it is reversed by trying every address."),
	}
}

// Indexes: the prune reads the rows by the end of their use, and the limit on a requester counts its rows.
func (ClientMetadata) Indexes() []z0.Index {
	return []z0.Index{z0.Fields("stale_until"), z0.Fields("requester")}
}

// Immutable: the one write of the API is the eviction, so the catalogue has no update, patch or restore of a row (no route, scope or control for what
// cannot happen), and an evicted row is never restored: the next fetch of its document brings it back. Its create and its erase stay in the catalogue,
// and the module's handler claims both (metadataOnly).
func (ClientMetadata) Immutable() bool { return true }

// metadataOnly are the writes of a cache row the module's handler alone makes (z0.Handler.Only): the create, and the erase of an evicted row, which
// would remove the record of the last redirect addresses and scopes the consents were given to. A row of the app that admits them, allow-all included,
// admits neither; the eviction (the delete) stays with the rows.
// Law: ModuleWrite.only_write_by_handler
var metadataOnly = []z0.Need{{Resource: "client_metadata", Op: z0.OpCreate}, {Resource: "client_metadata", Op: z0.OpErase}}
