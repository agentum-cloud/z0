# Evaluating z0

What an evaluator checks, what z0 does today with the document and the test that pin it, and what it does not do. The tier of each
surface (Promised, Experimental) is its row in [stability.md](stability.md); before 1.0 a Promised row may still change in a minor
release, listed under Breaking. Plans are in [roadmap.md](roadmap.md); who can reach an app and what z0 does about it, in
[threat-model.md](threat-model.md).

| Check | Today | Not today |
|---|---|---|
| **Authorization** (a clerk sees only their own orders) | Permission tables are data, closed until a table names a resource; a read's rows become SQL filters, so a list and a get agree ([policy.md](policy.md)): TestAnAppWithNoRuleOpensNothing, TestAPolicyIsNotBypassedByBatchOrMCP | The ceiling and the accepted disclosures of [policy-reference.md](policy-reference.md), "What a policy does not do" |
| **Separation of duties** (a clerk must not approve their own purchase) | The writers of a record, an agent apart from its person, read by a row ([policy-reference.md](policy-reference.md), "Separation of duties: the writers of a record"): TestTheStrictRuleOfTheExample, TestTheApproversOwnAgentIsCountedByTheExample | |
| **Approvals** (four eyes) | In core: a write cites the request, and core checks it in the write's own transaction ([policy-reference.md](policy-reference.md), "Approvals"): TestFourEyesActivation, TestApprovalRequestLife, TestSecondUseRefused | |
| **Audit trail** (who changed the price, from what to what) | `contrib/audit`, written by a trigger in the write's transaction ([audit.md](audit.md)): TestNoExtraRows, TestEraseScrubsTheTrail | The writes it does not see, and it is no security boundary ([audit.md](audit.md), "What it does not record") |
| **Sign-in and identity** | An OAuth resource server ([auth.md](auth.md)): TestAuthTheVerifierCannotLetARequestThroughByFailing. An OIDC verifier, `contrib/identity/oidc`: TestDiscovery. Users, passkeys, TOTP, API keys and an OAuth and OpenID provider, `contrib/identity` ([identity.md](identity.md)): TestEveryPasskeyCeremonyRequiresUserVerification, TestMFAStepOnce, TestAKeyIsNeverWiderThanItsMinterAndNeverHoldsTheOldKeysScope, TestACodeIsIssuedOnceADenialConsumesAndAnExpiredOrSignedOutRequestIsGone | SAML and SCIM: through your identity provider ([roadmap.md](roadmap.md), "Not planned") |
| **AI agents** | A key an agent holds is never a person, and `/mcp` lowers a person's token to an agent ([auth.md](auth.md), "Who is calling: the kind"): TestMCPCarriesTheKindOfTheToken. A high-impact delete is marked on every surface: TestAHighImpactRowIsMarkedOnEverySurface. A record's text is data: TestARecordsTextIsDataToAnAgent | Telling a person from an AI that holds the person's token ([auth.md](auth.md), "What the kind is not") |
| **Secrets** | In no answer, sealed at rest under the key encryption key ([schema.md](schema.md), "Secret"): TestSecretNeverLeaves, TestSecretIsSealedAtRest | No log is scrubbed (stability §5 "Secret, the method of FieldBuilder") |
| **Concurrent writes** | Each transaction at the isolation it needs, retried; `If-Match` and `Idempotency-Key` ([lifecycle.md](lifecycle.md) §4): TestARetriedWriteIsNotLimitedToTenRuns, TestETagAndIfMatch, TestIdempotentCreateReplays | |
| **Side effects and flows** | An outbox written in the write's transaction ([outbox.md](outbox.md)): TestAHandlerGetsOneEventPerWriteAndNoActor. Flows that survive a restart, compensate and run on schedules ([flow.md](flow.md)): TestWaitSurvivesRestart, TestCompensateReverseOrder, TestMissedWindowRunsOnce | What [flow.md](flow.md), "Not in this release", lists |
| **Files** | In PostgreSQL or S3 ([schema.md](schema.md), "Files"): TestStoreFiles, TestFilesContract, TestAppFilesInTheBucket | |
| **Hosting and data residency** | You host it: your process, your PostgreSQL ([schema.md](schema.md) §3) | A tenant is a field copied onto each record, compared by a table ([relations.md](relations.md), "Tenancy through an edge") |
| **Telemetry** | None: no Go file of any module holds an address of its own to call: TestNoTelemetry. The calls z0 makes go to a host the app or its rows name: OIDC discovery (the issuer), client metadata and back-channel logout (a client's registered URL, [identity.md](identity.md)), mail and S3 (the transport and the bucket the app gives, [contrib/mail](../contrib/mail/README.md), [contrib/storage-s3](../contrib/storage-s3/README.md)); a flow step calls an operation of the app, not a URL ([flow.md](flow.md), "The definition") | |
| **Upgrade and stability** | Promised, Experimental and Not promised rows, each pinned by its tests, and a deprecation period ([stability.md](stability.md)): TestStabilityIsComplete; a way back is written for an operator to apply ([schema.md](schema.md), "Going back") | |
| **Supply chain** | `gosec` and `govulncheck` over every module in the gate ([contributing.md](contributing.md), "The scanners") | An SBOM, signed releases |
| **Security review** | The [threat model](threat-model.md) | No outside audit and no disclosure process |
| **Licence** | Apache-2.0: TestLicenseIsApache | |
| **Support** | | No commercial support or SLA |
| **Admin UI** | A browser explorer of the API: TestTheRootLinksTheExplorerAndOpenAPIAndSendsABrowserToTheExplorer | An admin UI ([roadmap.md](roadmap.md)) |
