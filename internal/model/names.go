// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "slices"

// The codes of a problem: which failure an answer is, in words that do not change (internal/rest keeps the table of them, with the status and
// what a client does about each). A code of one field's fault is in field.go; the codes a write is refused with below the REST layer are beside
// what refuses it (CodeActionRefused, CodeApprovalRefused, CodeLastOwner, CodeUnknownReference, CodeContention).
const (
	CodeForbidden                      = "forbidden"                        // a refusal of a decision table ([Refuse]) by a deny row or the default
	CodeUndetermined                   = "undetermined"                     // a refusal of a decision table ([Refuse]) whose rows cannot be computed
	CodeListNotShown                   = "list_not_shown"                   // one that would read a list which they may not see whole: no record that is made up helps
	CodeNotShown                       = "not_shown"                        // a trial of a table (evaluate) that would read what the caller could not read by themselves
	CodeNoSuchPath                     = "no_such_path"                     // a path no resource has
	CodeMethodNotAllowed               = "method_not_allowed"               // a method the path does not take
	CodeInvalidQuery                   = "invalid_query"                    // a query parameter that is unknown, repeated or has a bad value
	CodeInvalidHeader                  = "invalid_header"                   // an If-Match, Content-Type or Idempotency-Key that cannot be used
	CodeUnsupportedMedia               = "unsupported_media"                // a body that is not JSON
	CodeBodyTooLarge                   = "body_too_large"                   // a body over the limit
	CodeNotAcceptable                  = "not_acceptable"                   // an Accept the entry of the service (GET /) cannot answer: it is only application/vnd.z0+json
	CodeInvalidBody                    = "invalid_body"                     // a body that is not one JSON object
	CodeInvalidRecord                  = "invalid_record"                   // a record whose fields do not pass their checks
	CodeInvalidBatch                   = "invalid_batch"                    // a batch that is not made as a batch is
	CodeInvalidOperation               = "invalid_operation"                // one operation of a batch that is not valid: an item of the errors of an invalid_batch, with its own status
	CodeNotFound                       = "not_found"                        // a record that is not there (or is deleted)
	CodeInsufficientScope              = "insufficient_scope"               // a request a rule refused because the token lacks scopes it names: only with WithAuth
	CodePreconditionFailed             = "precondition_failed"              // an If-Match that is not the version of the record
	CodePreconditionRequired           = "precondition_required"            // a write with no If-Match, or with *
	CodeUniqueConflict                 = "unique_conflict"                  // a value that a Unique field already has
	CodeReferenced                     = "referenced"                       // a delete of a record that a live record names, an erase of one that any record names
	CodeInUse                          = "in_use"                           // an erase of a record that a flow run still going works on
	CodeStale                          = "stale"                            // an action on an outbox row that changed after it was judged, with no If-Match (one is a precondition_failed)
	CodeOutcomeUnknown                 = "outcome_unknown"                  // a write whose COMMIT was lost: it may or may not have happened
	CodeTooManyParameters              = "too_many_parameters"              // a read whose statement would bind over 65,535 parameters (a scope and a filter together)
	CodeChainTooDeep                   = "chain_too_deep"                   // a write that sets a self edge so that a chain would pass the K steps of a path (z0.policy.path_depth)
	CodeTimeout                        = "timeout"                          // a read the database cancelled at its statement timeout (z0.store.list_timeout): narrower, or later; a write whose first try outlasted the retry budget: later
	CodeKeyReused                      = "key_reused"                       // an Idempotency-Key used with a different request
	CodeUnauthorized                   = "unauthorized"                     // a request with no token, or one the verifier refused: only with WithAuth
	CodeInsufficientUserAuthentication = "insufficient_user_authentication" // a login too weak or too old for the request (RFC 9470): z0.WriteStepUp
	CodeInvalidHost                    = "invalid_host"                     // a Host that is neither an IP address, nor localhost, nor a name of Z0_ALLOWED_HOSTS
	CodeInvalidOrigin                  = "invalid_origin"                   // a write a browser sent from another origin
	CodeHookRefused                    = "hook_refused"                     // the hook of the resource refused the record
	CodeDatabaseRefused                = "database_refused"                 // a CHECK or a trigger of the app refused the write
	CodeInternal                       = "internal_error"                   // the server's own fault
)

// The resources core declares, by name (the root package holds their schemas).
const (
	ResDecision        = "decision"
	ResDecisionVersion = "decision_version"
	ResFlow            = "flow"
	ResFlowVersion     = "flow_version"
	ResFlowRun         = "flow_run"
	ResFlowStep        = "flow_step"
	ResFlowWait        = "flow_wait"
	ResFlowScan        = "flow_scan"
	ResFlowTask        = "flow_task"
	ResApprovalRequest = "approval_request"
	ResApproval        = "approval"
	ResOutboxMessage   = "outbox_message"
)

// ClosedResources supplies the generated request label, routing and retention.
// Law: Duties.targets
func ClosedResources() []string {
	return []string{ResDecision, ResDecisionVersion, ResFlow, ResFlowVersion, ResFlowTask, ResApprovalRequest, ResApproval, ""}
}

// IsDefinition covers the same resources on one login and on two.
// Law: Duties.targets
func IsDefinition(r string) bool {
	return r != "" && r != ResApprovalRequest && r != ResApproval && slices.Contains(ClosedResources(), r)
}

// The actions of core's resources that more than one package names; the actions of a flow run are internal/flow's.
const (
	ActionActivate   = "activate"   // a version of a decision or a flow is put in force, and a pending record of a Digest resource gets its value
	ActionRegenerate = "regenerate" // an active record of a Digest resource gets a new value, and the old digest stays open for a window
	ActionCancel     = "cancel"     // an approval request that is open ends
)

// The statuses of an approval_request: open takes votes and the one run, used is written by the run, cancelled by the cancel.
const (
	RequestOpen      = "open"
	RequestUsed      = "used"
	RequestCancelled = "cancelled"
)
