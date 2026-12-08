// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import "github.com/agentum-cloud/z0"

// Every resource of the module belongs to no partition: a person, a key, a session, a signing key, a client and a grant are the app's,
// not one company's. An app that partitions its data ([z0.WithPartitioning]) starts with the module as it is; the module writes these
// tables as itself, with no actor and no partition, which a partitioned resource would refuse.

// Partition makes the users Global.
func (User) Partition() z0.Partition { return z0.Global() }

// Partition makes the API keys Global.
func (APIKey) Partition() z0.Partition { return z0.Global() }

// Partition makes the sessions Global.
func (Session) Partition() z0.Partition { return z0.Global() }

// Partition makes the signing keys Global.
func (SigningKey) Partition() z0.Partition { return z0.Global() }

// Partition makes the OAuth clients Global.
func (OAuthClient) Partition() z0.Partition { return z0.Global() }

// Partition makes the OAuth grants Global.
func (OAuthGrant) Partition() z0.Partition { return z0.Global() }
