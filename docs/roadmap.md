# Roadmap

Plans, not promises, and no dates. Each row has one status: **Next** (the work after this release), **Later** (wanted, not
scheduled) or **Not planned** (with the reason). What ships today is in [evaluating.md](evaluating.md).

| Item | Status |
|---|---|
| An admin UI built from the catalogue of operations (`contrib/ui` holds only its theme today, [ui.md](ui.md)) | Later |
| Random tests of the Go code against the Lean model, the policy engine first (below) | Later |
| An outside security review and a disclosure process | Later |
| Integration points for payment, tax and CRM services | Not planned here: the integration point is open (handlers, [outbox.md](outbox.md); flows, [flow.md](flow.md)); ready-made adapters live outside this repository |
| SAML and SCIM | Not planned: use your identity provider through OpenID Connect ([auth.md](auth.md)) |
| Tenant isolation built into the core | Not planned: a tenant is data, judged by the tables ([relations.md](relations.md), "Tenancy through an edge") |
| Waiting for a message that is no record, parallel branches, a loop with no bound in a flow | Not planned ([flow.md](flow.md), "Not in this release") |

## Lean and Go

Like Cedar, z0 models its core rules in Lean 4 and proves them with machine-checked proofs, using only Lean's standard axioms. The
proofs are about the model; tests check the Go code, and each core mechanism names the law it implements in a `// Law:` line
(TestLawLines). Cedar's second step, checking the real code against the model on random inputs, is the "Random tests" row above. The
laws are in a repository that is private for now.

## 1.0

The goal of 1.0: **z0, the most secure web framework for the AI era**. It will be claimed only after:

1. an outside security review;
2. a disclosure process that has run;
3. the random comparison of the Go code with the Lean model, run by the gate;
4. about a year in public.

Until then, z0 states what it does and the test that shows it.
