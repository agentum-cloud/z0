// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

// Every resource of the module belongs to no partition: a person, a key, a session, a signing key, a client and a grant are the app's,
// not one company's. An app that partitions its data ([z0.WithPartitioning]) starts with the module as it is; the module writes these
// tables as itself, with no actor and no partition, which a partitioned resource would refuse.

// Global makes the users Global.
func (User) Global() bool { return true }

// Global makes the API keys Global.
func (APIKey) Global() bool { return true }

// Global makes the sessions Global.
func (Session) Global() bool { return true }

// Global makes the signing keys Global.
func (SigningKey) Global() bool { return true }

// Global makes the OAuth clients Global.
func (OAuthClient) Global() bool { return true }

// Global makes the OAuth grants Global.
func (OAuthGrant) Global() bool { return true }
