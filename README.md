# z0

[![release](https://img.shields.io/github/v/release/agentum-cloud/z0)](https://github.com/agentum-cloud/z0/releases)
[![Go reference](https://pkg.go.dev/badge/github.com/agentum-cloud/z0.svg)](https://pkg.go.dev/github.com/agentum-cloud/z0)
[![npm](https://img.shields.io/npm/v/@agentum-cloud/z0-sdk)](https://www.npmjs.com/package/@agentum-cloud/z0-sdk)
[![license](https://img.shields.io/github/license/agentum-cloud/z0)](LICENSE)

### AI agents can work in your business app. Your rules still decide.

If your AI agent is an employee, z0 is the workplace: the records, the workflows, and the rules.

<picture>
  <source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.15.0/still-dark.webp">
  <source media="(prefers-reduced-motion: reduce)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.15.0/still-light.webp">
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.15.0/film-dark.webp">
  <img src="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.15.0/film-light.webp" width="830" alt="A silent film of 109 seconds. Bob&#39;s AI tries to approve an invoice, and is refused with 403 and the name of the line that says so, a-person-decides.
Then from the start: Lan has Claude Code build an invoice app, signs in, invites Bob, and chooses who may use the invoices. Bob writes one, and neither he nor his AI may approve it.
Lan&#39;s AI writes a new rule. It counts once she has read it and put it in force, and Bob approves. She asks for a workflow that cancels what nobody approves; her rules would stop it too, so the AI asks, and she lets it. It waits three days and survives a restart. An invoice tells who did what.">
</picture>

Alice wrote an order, so she cannot pay it. Neither can her AI agent. Bob can. [How](#a-mistake-it-stops)

z0 is an open-source Go framework for business apps, on PostgreSQL. You say what an order is and what can be done to it. z0 serves the API,
the screens, the sign-in, the workflows and a door for AI agents, and asks the same rules at every one of them.

**[Try it](#try-it)** · [What you get](#what-you-get) · [Roadmap](docs/roadmap.md)

z0 is not 1.0, and [some things are missing](#what-is-missing). Much of it was written with AI, so [it is checked hard](#why-trust-it).

| | You | For example |
|---|---|---|
| **1** | Say what you work with. Your AI writes it down in Go | "An order has a customer and a total. It can be paid, shipped, cancelled." |
| **2** | Choose who may do what, on a screen | "Nobody pays an order they wrote." |
| **3** | Let people and AI in | One set of records, one set of rules |

## Why z0

AI can build an app in an afternoon. Who checks it? z0 holds the code that is the same in every app once, where it can be checked properly.
Your AI writes only what is special about your business.

| Without z0 | With z0 |
|---|---|
| Your AI writes a permission check for every endpoint. One forgotten check is a hole | One rule, asked on every path |
| You hide the button, but the API still takes the request | The API refuses it too, from a person or an AI, and names the rule |
| An AI changes who may do what, and you find out later | It waits for a person's yes, who reads what would change |
| Data, permissions and automation are three systems, glued together | One model: a rule reads your fields, and every step of a workflow asks your rules |

## A mistake it stops

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screens/order-alice-dark.webp">
  <img src="docs/screens/order-alice-light.webp" width="413" alt="Alice wrote this order, so she gets no Pay. Her screen of the new order SO-2026-0199 says: not possible for you now, Pay: âNot by who wrote itâ, with a link to the rule. It has Edit, Cancel, and a menu that holds Delete alone.">
</picture>
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screens/order-bob-dark.webp">
  <img src="docs/screens/order-bob-light.webp" width="413" alt="Bob did not write it, so he may pay it. His screen of the same order has one button, Pay.">
</picture>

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
{"key": "not-by-who-wrote-it", "then": {"effect": "deny"}, "when": {"all": [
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
  "row": "not-by-who-wrote-it",
  "status": 403,
  "title": "Forbidden"
}
```

Bob pays. The check is one row, asked on every path: no endpoint can forget it.

Then Alice's AI asks to take the row away. z0's own first rules make every AI wait
for a person's yes, so Bob reads what would change:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screens/rule-asked-dark.webp">
  <img src="docs/screens/rule-asked-light.webp" width="830" alt="What Bob reads: Put Order, version 2, in force? Asked by alice, through the agent alice-agent. What changes: 1 line.
âNot by who wrote itâ is taken away: now somebody who asks to pay an order that they wrote, or had an agent write, is refused; after, there is no such line any more. At the foot are the buttons Approve and Reject.">
</picture>

**Out of the box, one owner can still remove this rule alone,** in person. [One more rule](docs/policy.md#approvals) asks a second person
for that too. [Run it](examples/orders/README.md), with these screens.

## What you get

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/declare-once-dark.svg">
  <img src="docs/diagrams/declare-once-light.svg" width="830" alt="Declare once. On the left you declare an order: its number, status, total and contact, and what can be done to it: pay, ship, cancel and return.
From that z0 serves an API with OpenAPI 3.1, links and actions in answers (HATEOAS), and tools for AI agents through an MCP server.
Also included: a policy engine that takes your rules as data, a workflow engine that takes your steps as data, and sign-in with OIDC for people and AI.
Under both stand the screens: lists, forms and approvals, on a desk and a phone. Rules and workflows are changed through the same API and MCP.">
</picture>

| You get | What it does for you |
|---|---|
| **[Rules](docs/policy.md)** | Who may do what is data. Everything is closed until a rule opens it. Change a rule while the app runs: you, or your AI with your yes. Try it first |
| **[A history](docs/audit.md)** | An owner sees who did what, person or AI, on the page of each record |
| **[Automation](docs/flow.md)** | Workflows that wait for days, survive a restart, undo, and run on a schedule. [A refund, approved and paid](examples/refund/README.md) |
| **[Sign-in](docs/identity.md)** | People by password or passkey, AI agents by OAuth with their person's consent, programs by an API key |
| **[Screens](docs/ui.md)** | Lists, forms and approvals, with no front end to write. [A page of your own](docs/ui.md#a-page-of-your-own) stands beside them |
| **[A door for AI](docs/mcp.md)** | An MCP server with two tools, `open` and `run`. Each record says what this caller may do with it now |
| **[A web API](docs/schema.md)** | OpenAPI 3.1, for any website, phone app or program |

<picture>
  <source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.15.0/short/rules-still-dark.webp">
  <source media="(prefers-reduced-motion: reduce)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.15.0/short/rules-still-light.webp">
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.15.0/short/rules-dark.webp">
  <img src="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.15.0/short/rules-light.webp" width="413" alt="Change a rule where you read it. Lan makes 100 into 200, tries it as Bob on an invoice of 150, and puts it in force. Bob can approve it.">
</picture>
<picture>
  <source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.9.0/short/trail-still-dark.webp">
  <source media="(prefers-reduced-motion: reduce)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.9.0/short/trail-still-light.webp">
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.9.0/short/trail-dark.webp">
  <img src="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.9.0/short/trail-light.webp" width="413" alt="See who did what, person or AI. The page of an invoice says that Bob approved it, and that it was made by Bob through an agent.">
</picture>
<picture>
  <source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.14.1/short/sign-in-still-dark.webp">
  <source media="(prefers-reduced-motion: reduce)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.14.1/short/sign-in-still-light.webp">
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.14.1/short/sign-in-dark.webp">
  <img src="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.14.1/short/sign-in-light.webp" width="413" alt="People, AI and programs sign in to the same app. Bob comes by an invitation, Claude Code with Bob&#39;s yes to what it asks for, and a program with a key.">
</picture>
<picture>
  <source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.9.0/short/workflow-still-dark.webp">
  <source media="(prefers-reduced-motion: reduce)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.9.0/short/workflow-still-light.webp">
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.9.0/short/workflow-dark.webp">
  <img src="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.9.0/short/workflow-light.webp" width="413" alt="A workflow waits for days and survives a restart. It waits for an invoice until 31 December; the app is started again, and it waits still.">
</picture>

## How much code is that?

Our [example ERP](examples/erp/README.md) starts closed. Its tests run twenty cases, from quotes to payroll, on
**1,283 lines of Go, 138 of SQL and 122 KB of rules and workflows written as JSON**. The owner puts them in force through the API in those tests.

That excludes test code and more than 50,000 lines of z0. [z0 UI](docs/ui.md) supplies the screens. Outside services are stand-ins.

## Try it

With Go 1.27 and Docker:

```sh
go run github.com/agentum-cloud/z0/cmd/z0@latest init shop
cd shop
docker compose up
```

When it says `serving`, open <http://localhost:8080/forgot> in Chrome or Firefox and give `owner@example.test`, the owner of this app. The code
is in the inbox at <http://localhost:8025>: no mail leaves your machine. Choose a password, and sign in.

Open Invoices. Nobody may use them until you choose: pick "Each their own", read the rule, and put it in force. Create an invoice and approve it.
Then invite `bob@example.test` under People, Invitations, and open the link in his mail in a private window. He
does not see your invoice, and cannot approve his own. You changed no file: the rule is data in your app.

Now ask your coding agent there:

> Read AGENTS.md. Add an optional reference number to invoices. Show it in the list and on the page of an invoice, let me filter by the exact
> number, and prove that an invoice from before the migration still loads.

It changes the app and stops. Who may use what is not its work, and your rule stays as you chose it.

To change a rule, choose another one under Rules, or write one [by hand](docs/by-hand.md). Or [let an AI draft it](docs/mcp.md#an-ai-that-operates-an-application): one that is connected to the running app,
in a task of its own, even in the same conversation. What it saves waits for your yes.

[One small app](docs/start.md) goes on from here.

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

The API, the agent tools, how a rule is written, actions, approvals and flows are **Stable**: changed only with a warning. The modules
**work, but may change** before 1.0 ("Experimental" in [stability](docs/stability.md)).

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
| [A list of every operation](docs/schema.md#the-catalogue) | [list](catalogue_test.go "TestTheCatalogueRouteServesTheOperationsInOrder") | none |

| Works, may change | Tests | Laws |
|---|---|---|
| [A history of changes](docs/audit.md) | [one row a write](contrib/audit/audit_test.go "TestEveryOperationLeavesOneRow") | [Audit](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Audit.lean) |
| [Settings within limits](docs/settings.md) | [limits](contrib/settings/highimpact_test.go "TestAWriteIsHeldToTheBoundsAndInForceAtOnce") | [Settings](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Settings.lean) |
| [Files in S3](contrib/storage-s3/README.md) | [S3](contrib/storage-s3/s3_test.go "TestAppFilesInTheBucket") | none |
| [Sign-in by your identity provider](docs/auth.md) | [a failure](auth_test.go "TestAuthTheVerifierCannotLetARequestThroughByFailing"), [discovery](contrib/identity/oidc/verify_test.go "TestDiscovery") | [OidcScope](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/OidcScope.lean) |
| [Or by z0](docs/identity.md): passwords, passkeys, codes, API keys, OAuth provider | [password](contrib/identity/login_test.go "TestLoginRequiresAVerifiedEmail"), [passkey](contrib/identity/passkey_z0_test.go "TestEveryPasskeyCeremonyRequiresUserVerification"), [code](contrib/identity/mfa_z0_test.go "TestMFAStepOnce"), [key](contrib/identity/keys_core_z0_test.go "TestAKeyIsNeverWiderThanItsMinterAndNeverHoldsTheOldKeysScope"), [OAuth](contrib/identity/provider_fix_test.go "TestACodeIsIssuedOnceADenialConsumesAndAnExpiredOrSignedOutRequestIsGone") | [Tokens](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Tokens.lean), [Passkey](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Passkey.lean), [Otp](https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/Otp.lean) |
| [z0 UI](docs/ui.md): lists, records, forms, actions and rules on a screen | [the menu](contrib/ui/menu_test.go "TestTheMenuHoldsWhatThePersonMayListAndNothingElse"), [in a browser](examples/orders/webui_test.go "TestTheAppInABrowser"), [the screens above](examples/orders/webui_test.go "TestTheExampleInABrowser") | none |
| [A page of your own in z0 UI](docs/ui.md#a-page-of-your-own), in React, for whoever the rules allow | [who has it](contrib/ui/page_test.go "TestAPageIsForWhoeverHasItsNeed"), [in an app](examples/ui-page/main_test.go "TestTheRowsDecideTheBoard") | none |

</details>

## More

- [Start](docs/start.md), [data](docs/schema.md), [rules](docs/policy.md), [workflows](docs/flow.md), [AI agents](docs/mcp.md),
  [sign-in](docs/identity.md), [deploying](docs/deploy.md), [operating](docs/operating.md), [balances](docs/balances.md), [plugins](docs/plugins.md),
  [relations](docs/relations.md), [evaluating](docs/evaluating.md), [front ends](docs/frontend.md), [third party](THIRD_PARTY.md).
- [Report a security problem](SECURITY.md), [contribute](CONTRIBUTING.md).
- License: [Apache-2.0](LICENSE).
