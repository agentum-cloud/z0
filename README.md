# z0

[![release](https://img.shields.io/github/v/release/agentum-cloud/z0)](https://github.com/agentum-cloud/z0/releases)
[![Go reference](https://pkg.go.dev/badge/github.com/agentum-cloud/z0.svg)](https://pkg.go.dev/github.com/agentum-cloud/z0)
[![npm](https://img.shields.io/npm/v/@agentum-cloud/z0-sdk)](https://www.npmjs.com/package/@agentum-cloud/z0-sdk)
[![license](https://img.shields.io/github/license/agentum-cloud/z0)](LICENSE)

**Let AI build your business app, in code you can still read.**

You describe your business: what an order is, who may pay it, what happens next. z0 runs the rest: the web API, sign-in, permissions,
workflows, and a door for AI agents that obeys the same rules as people.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screens/order-alice-dark.webp">
  <img src="docs/screens/order-alice-light.webp" width="413" alt="Alice wrote this order, so she gets no Pay. Her screen of the new order SO-2026-0199 has Edit, Cancel, and a menu that holds Delete alone.">
</picture>
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screens/order-bob-dark.webp">
  <img src="docs/screens/order-bob-light.webp" width="413" alt="Bob did not write it, so he may pay it. His screen of the same order has one button, Pay.">
</picture>

One order, two people, one rule. [How](#a-mistake-it-stops)

z0 is an open-source web framework in Go, on PostgreSQL. Your app is code and rules in your own repository, and its screens are drawn from
them. z0 is not 1.0, and [some things are missing](#what-is-missing). Much of it was written with AI, so [it is checked hard](#why-trust-it).

**[Try it](#try-it)** · [How much code](#how-much-code-is-that) · [Roadmap](docs/roadmap.md)

## Why z0 exists

AI can build an app in an afternoon. Who checks it?

In a general framework, your AI writes every endpoint, every permission check and every test. It spends tokens to write them, and again
each time it reads them. One forgotten check is a hole. A few months later nobody controls the code, the AI included.

Most of that code is the same in every app. So z0 holds it once, where it can be checked properly. Your AI writes only what
is special about your business.

## Declare once, get all of this

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/declare-once-dark.svg">
  <img src="docs/diagrams/declare-once-light.svg" width="830" alt="Declare once. On the left you declare an order: its number, status, total and contact, and what can be done to it: pay, ship, cancel and return. From that z0 serves an API with OpenAPI 3.1, links and actions in answers (HATEOAS), and tools for AI agents through an MCP server. Also included: a policy engine that takes your rules as data, a workflow engine that takes your steps as data, and sign-in with OIDC for people and AI. Under both stand the screens: lists, forms and approvals, on a desk and a phone. Rules and workflows are changed through the same API and MCP.">
</picture>

| You get | What it does for you |
|---|---|
| **A web API** with OpenAPI 3.1 | Any website, phone app or program can use your app. |
| **Answers that show the next step** (HATEOAS) | Each record says what this caller may do with it now |
| **Screens** ([z0 UI](docs/ui.md)) | A module you add: lists, forms, approvals and your rules in sentences, with no front end to write. [A page of your own](docs/ui.md#a-page-of-your-own) stands beside them |
| **An MCP server** | AI agents work in your app with two tools, `open` and `run` |
| **Sign-in for people and AI** | A module you add: passwords, passkeys, second factors, API keys, OAuth and OpenID Connect. An AI gets in with its person's consent, and only the scopes granted |
| **A policy engine** | Who may do what is data. Everything is closed until a rule opens it |
| **A workflow engine** | Steps that wait for days, survive a restart, undo, and run on a schedule |
| **What bigger companies ask for** | Approval by a second person, a history of changes (a module), encrypted secrets |

Rules and workflows are data, so a person, or an AI with a person's yes, changes them while the app runs.

## One data model for everything

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/one-model-dark.svg">
  <img src="docs/diagrams/one-model-light.svg" width="830" alt="One data model. A refund request holds an amount of 150, asked by Ann, status new. The same record feeds a rule and a workflow. The rule: a manager approves, never the one who asked. The workflow has four steps, each with an operation the API already has: Ann asks for a refund; over 100, it waits for a manager; the refund is paid; the customer gets mail. Rules are checked at every step.">
</picture>

Often data, permissions and automation are three systems, glued together. In z0 they are one model:

- **Your data is ready for rules.** A rule can read the fields you declare, except secrets, files and free-form JSON.
- **Your operations are ready for workflows.** Create, read, list, change, delete, or an action of your own such as `approve`: each can
  be a step. Uploads, downloads and batches cannot.

z0 checks each rule and each workflow against your app when it is saved, and every step of a workflow must pass the rules too.
[examples/refund](examples/refund/README.md) runs this approval and payment.

## A mistake it stops

Alice writes an order. Somebody else must pay it. You hide her button, but the API still takes the request, from her or her AI agent.

In z0, you or your AI declare what can happen to an order:

```go
func (Order) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("pay").Sets("status", "paid").From("new"),
		z0.Act("ship").Sets("status", "shipped").From("paid"),
		z0.Act("cancel").Sets("status", "cancelled").From("new").HighImpact(),
		z0.Act("return").Sets("status", "returned").From("shipped").Input("return_reason"),
	}
}

func (Order) Writers() bool { return true }
```

`Writers` remembers who wrote the order. Then one rule refuses `pay` to whoever wrote it, or had an agent write it:

```json
{"key": "four-eyes", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "eq": "pay"},
  {"field": "$request.writers", "intersects": {"set": [
    {"ref": "$actor.id"}, {"ref": "$actor.via"}]}}]}}
```

Alice tries to pay, or sends her agent. Both get this:

```text
403 {
  "code": "forbidden",
  "decision": "orders",
  "detail": "a policy refused the request",
  "row": "four-eyes",
  "status": 403,
  "title": "Forbidden"
}
```

Bob pays. The check is one row, asked on every path: no endpoint can forget it.

Then Alice's AI asks to take the row away. z0's own first rules make every AI wait
for a person's yes, so Bob reads what would change:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screens/rule-asked-dark.webp">
  <img src="docs/screens/rule-asked-light.webp" width="830" alt="What Bob reads: Put Order, version 2, in force? Asked by alice, through the agent alice-agent. What changes: 1 line. Four eyes is taken away: now somebody who asks to pay an order that they wrote, or had an agent write, is refused; after, there is no such line any more. At the foot are the buttons Approve and Reject.">
</picture>

**Out of the box, one owner can still remove this rule alone,** in person. [One more rule](docs/policy.md#approvals) asks a second person
for that too. [Run it](examples/orders/README.md), with these screens.

## How much code is that?

Our [example ERP](examples/erp/README.md) runs twenty business cases, from quotes to payroll, on **1,277 lines of Go, 138 of SQL and
131 KB of rules and workflows written as JSON**. It stands on more than 50,000 lines of z0 that you neither write nor maintain.

Its tests are not counted, its screens are [z0's](docs/ui.md), and its bank and other outside services are stand-ins. We have not built it
in another framework to compare.

## Who it is for

- **You run a business** and build with AI. You read the rules on a screen; to change one, ask your AI, and see what changes before you
  say yes.
- **You code with AI.** You review business logic, not the hundredth permission check.

## Try it

With Go 1.27, PostgreSQL 18 and its `psql`, in an empty directory:

```sh
mkdir shop && cd shop
go mod init example.com/shop
go get -tool github.com/agentum-cloud/z0/cmd/z0
go tool z0 init
go mod tidy
go generate ./...
createdb shop  # PostgreSQL 18 or later
export DATABASE_URL=postgres://localhost/shop
go run . ddl | psql "$DATABASE_URL"
go run . init --owner ann  # puts the first tables in force; ann may change them
DEV_LOGIN=1 go run .  # open http://localhost:8080/_explorer and give the token ann
```

Open `/invoices` and create an invoice. Then give the token `bob`: he does not see it. That rule is a row of `policy/seed.json`.
This app has no screens yet: [z0 UI](docs/ui.md) adds them.

Now ask your coding agent there:

> Read AGENTS.md. Add payments to invoices. Everyone signed in may read invoices and record a payment, but whoever wrote an invoice may
> not record its payment. Apply it to my trial app as ann, and show me ann refused and bob accepted.

**The trial login has no password.** It is for your own machine, off unless `DEV_LOGIN=1`. Never put a proxy or a tunnel in front of
it, and delete it before you serve anyone.

## Why trust it?

A hole in z0 is a hole in every app on it. So:

1. **Automated tests check the code.** [Every promise](docs/stability.md) names its test.
2. **Math checks the core rules.** [z0-laws](https://github.com/agentum-cloud/z0-laws) holds the proofs, in Lean, a language where the
   computer checks each step.
3. **We audit the proofs.** A proof can be valid and say nothing useful. [notqed](https://github.com/agentum-cloud/notqed) looks for that.

> Like Cedar, z0 models its core rules in Lean 4 and proves them with machine-checked proofs, using only Lean's standard axioms. The
> proofs are about the model; tests check the Go code. Cedar's second step, checking the real code against the model on random inputs, is
> on our roadmap.

## What is missing

- No outside security audit yet, and no 1.0: [stability](docs/stability.md) says what may change.
- [z0 UI](docs/ui.md) is new and not finished. For a front end of your own there is
  [a TypeScript client](contrib/ui/web/packages/sdk/README.md).
- z0 enforces the rules you write. It cannot know that they are right, or tell a person from an AI with that person's own token.

[What z0 does not protect](docs/threat-model.md).

## What works today

The API, the agent tools, actions, approvals and flows are **Stable**: changed only with a warning. The modules, and how a rule is
written, **work, but may change** before 1.0 ("Experimental" in [stability](docs/stability.md)).

<details><summary>Every feature, with its tests in the code and its laws in the model</summary>

| Stable | Tests | Laws |
|---|---|---|
| [An API from your types](docs/schema.md): filters, pages, batches, OpenAPI | [filters](internal/rest/query_test.go "TestListFiltersAndSort"), [batches](internal/rest/batch_test.go "TestBatchDoesEveryOperationInOrder"), [OpenAPI](internal/rest/contract_test.go "TestTheOpenAPINamesOfOneResource") | none |
| [One rule on every path](docs/policy.md), read in the write's transaction | [batch, MCP](policy_test.go "TestAPolicyIsNotBypassedByBatchOrMCP"), [a race](policy_test.go "TestAWriteRacingAnActivationIsJudgedByTheTableItReads") | [Policy](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Policy.lean), [Tables](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Tables.lean) |
| [Closed until a table opens it](docs/policy.md#closed-by-default) | [no rule](app_test.go "TestAnAppWithNoRuleOpensNothing") | [Tables](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Tables.lean) |
| [Tools for AI agents (MCP)](docs/mcp.md) | [tools](internal/mcp/server_test.go "TestTheToolsAndWhatTheyTellAHost") | none |
| [A browser explorer](docs/hypermedia.md), not an admin panel; its page may change | [start page](cli_test.go "TestTheRootLinksTheExplorerAndOpenAPIAndSendsABrowserToTheExplorer") | none |
| [An old copy never overwrites; a request sent twice counts once](docs/lifecycle.md) | [old copy](internal/rest/handler_test.go "TestETagAndIfMatch"), [sent twice](internal/rest/idem_test.go "TestIdempotentCreateReplays") | [Actions: the old copy](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Actions.lean) |
| [Who made and last changed a record](docs/hypermedia.md#4-system-fields) | [fields](internal/rest/handler_test.go "TestSystemFields") | none |
| [Secrets in no answer](docs/schema.md#secret) | [answers](secret_test.go "TestSecretNeverLeaves") | [Secret](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Secret.lean) |
| [Migrations planned from your types](docs/operating.md#migrations) | [plan, check](cli_test.go "TestMigrateDiffThenCheckThenLint") | none |
| [Secrets encrypted in the database](docs/schema.md#secret) | [at rest](secret_test.go "TestSecretIsSealedAtRest") | [Sealed](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Sealed.lean) |
| [Answers list the actions you may take](docs/hypermedia.md) | [a denied action](actions_test.go "TestARuleThatDeniesAMoveRefusesItAndHidesItsControl") | [Controls](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Controls.lean) |
| [A status changes by named steps](docs/lifecycle.md) | [steps](actions_test.go "TestAStrictFieldOverREST"), [a race](actions_test.go "TestTwoRacingMovesHaveOneWinner") | [Actions](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Actions.lean) |
| [An agent's write counts as its person's](docs/policy-reference.md#separation-of-duties-the-writers-of-a-record) | [a person](examples/orders/demo_test.go "TestNobodyPaysTheirOwnOrder"), [their agent](examples/orders/demo_test.go "TestTheAgentOfTheCreatorIsRefusedToo") | [Delegation](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Delegation.lean) |
| [Approval by a second person](docs/policy.md#approvals) | [four eyes](approvals_test.go "TestFourEyesActivation"), [used once](approvals_test.go "TestSecondUseRefused"), [an AI waits](examples/orders/demo_test.go "TestWhatTheAgentAsksForWaitsForAPerson") | [ApprovalRequest](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/ApprovalRequest.lean) |
| [High-impact actions are marked](docs/mcp.md) | [marks](actions_test.go "TestAHighImpactRowIsMarkedOnEverySurface") | none |
| [Your code after a save, again if it fails](docs/outbox.md) | [once a write](outbox_test.go "TestAHandlerGetsOneEventPerWriteAndNoActor"), [again](outbox_test.go "TestAFailingHandlerIsCalledAgainAndItsSiblingIsNot") | [Outbox](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Outbox.lean), [OutboxRows](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/OutboxRows.lean) |
| [Flows that wait, undo and run on schedule](docs/flow.md) | [wait](flow_wait_test.go "TestWaitSurvivesRestart"), [undo](flow_undo_test.go "TestCompensateReverseOrder"), [schedule](flow_schedule_test.go "TestMissedWindowRunsOnce") | [FlowWait](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/FlowWait.lean), [FlowMoves](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/FlowMoves.lean), [Schedule](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Schedule.lean) |
| [Files](docs/schema.md#files), kept in PostgreSQL | [PostgreSQL](internal/postgres/files_test.go "TestFilesContract") | [Files](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Files.lean) |

| Works, may change | Tests | Laws |
|---|---|---|
| [A history of changes](docs/audit.md) | [one row a write](contrib/audit/audit_test.go "TestEveryOperationLeavesOneRow") | [Audit](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Audit.lean) |
| [Settings within limits](docs/settings.md) | [limits](contrib/settings/highimpact_test.go "TestAWriteIsHeldToTheBoundsAndInForceAtOnce") | [Settings](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Settings.lean) |
| [A list of every operation](docs/schema.md#the-catalogue) | [list](catalogue_test.go "TestTheCatalogueRouteServesTheOperationsInOrder") | none |
| [Files in S3](contrib/storage-s3/README.md) | [S3](contrib/storage-s3/s3_test.go "TestAppFilesInTheBucket") | none |
| [Sign-in by your identity provider](docs/auth.md) | [a failure](auth_test.go "TestAuthTheVerifierCannotLetARequestThroughByFailing"), [discovery](contrib/identity/oidc/verify_test.go "TestDiscovery") | [OidcScope](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/OidcScope.lean) |
| [Or by z0](docs/identity.md): passwords, passkeys, codes, API keys, OAuth provider | [password](contrib/identity/login_test.go "TestLoginRequiresAVerifiedEmail"), [passkey](contrib/identity/passkey_z0_test.go "TestEveryPasskeyCeremonyRequiresUserVerification"), [code](contrib/identity/mfa_z0_test.go "TestMFAStepOnce"), [key](contrib/identity/keys_core_z0_test.go "TestAKeyIsNeverWiderThanItsMinterAndNeverHoldsTheOldKeysScope"), [OAuth](contrib/identity/provider_fix_test.go "TestACodeIsIssuedOnceADenialConsumesAndAnExpiredOrSignedOutRequestIsGone") | [Tokens](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Tokens.lean), [Passkey](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Passkey.lean), [Otp](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Otp.lean) |
| [z0 UI](docs/ui.md): lists, records, forms, actions and rules on a screen | [the menu](contrib/ui/menu_test.go "TestTheMenuHoldsWhatThePersonMayListAndNothingElse"), [in a browser](examples/orders/webui_test.go "TestTheAppInABrowser"), [the screens above](examples/orders/webui_test.go "TestTheExampleInABrowser") | none |
| [A page of your own in z0 UI](docs/ui.md#a-page-of-your-own), in React, for whoever the rules allow | [who has it](contrib/ui/page_test.go "TestAPageIsForWhoeverHasItsNeed"), [in an app](examples/ui-page/main_test.go "TestTheRowsDecideTheBoard") | none |

</details>

## More

- [Start](docs/start.md), [data](docs/schema.md), [rules](docs/policy.md), [workflows](docs/flow.md), [AI agents](docs/mcp.md),
  [sign-in](docs/identity.md), [operating](docs/operating.md), [plugins](docs/plugins.md), [relations](docs/relations.md),
  [evaluating](docs/evaluating.md), [front ends](docs/frontend.md), [third party](THIRD_PARTY.md).
- [Report a security problem](SECURITY.md), [contribute](CONTRIBUTING.md).
- License: [Apache-2.0](LICENSE).
