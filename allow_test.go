// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import "context"

// allowAll is the rule of the test resources that are about a feature, not about authorization: it lets every request through, so
// these tests run as a deployed app does (an app with a rule), with no WithUnsafeOpenAccess. The tests of authorization declare
// their own rules.
func allowAll(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }

func (Order) Policy() Rule       { return allowAll }
func (Voucher) Policy() Rule     { return allowAll }
func (VoucherLine) Policy() Rule { return allowAll }
func (Tuned) Policy() Rule       { return allowAll }
func (Gauge) Policy() Rule       { return allowAll }
func (Driver) Policy() Rule      { return allowAll }
func (Counter) Policy() Rule     { return allowAll }
func (Chit) Policy() Rule        { return allowAll }
func (Berth) Policy() Rule       { return allowAll }
func (Sku) Policy() Rule         { return allowAll }
func (Shipment) Policy() Rule    { return allowAll }
func (Quote) Policy() Rule       { return allowAll }
func (QuoteLine) Policy() Rule   { return allowAll }
func (Note) Policy() Rule        { return allowAll }
func (Strongbox) Policy() Rule   { return allowAll }
func (Sale) Policy() Rule        { return allowAll }
func (Invoice) Policy() Rule     { return allowAll }
func (Hooked) Policy() Rule      { return allowAll }
func (Ovr) Policy() Rule         { return allowAll }
func (Spy) Policy() Rule         { return allowAll }
func (Pinned) Policy() Rule      { return allowAll }
func (Pairing) Policy() Rule     { return allowAll }
func (Counted) Policy() Rule     { return allowAll }
func (Contract) Policy() Rule    { return allowAll }
func (Cart) Policy() Rule        { return allowAll }
func (CartLine) Policy() Rule    { return allowAll }
func (Bundle) Policy() Rule      { return allowAll }
func (Wrong) Policy() Rule       { return allowAll }
func (StrictWrong) Policy() Rule { return allowAll }
func (Customer) Policy() Rule    { return allowAll }
func (Strongroom) Policy() Rule  { return allowAll }
func (Relay) Policy() Rule       { return allowAll }
func (RelayLeg) Policy() Rule    { return allowAll }
func (Swallow) Policy() Rule     { return allowAll }
