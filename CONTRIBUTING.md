# Contributing to z0

z0 is before v1.0.0 and its API still changes. Open an issue before a large change, so that nobody writes what cannot be merged.
A security problem goes to [SECURITY.md](SECURITY.md), never to an issue.

## What helps most

- **A bug** with the smallest declaration, policy rows and request that show it, or a failing test.
- **A document that misled you**: what you read, what you expected, what happened.
- **A small fix with its test.** A change of behaviour comes with a test that fails without it.

## Check your change

```sh
docker compose up -d      # PostgreSQL 18, PgBouncer, an S3 server and a mail server, on localhost
bin/check --compile       # after each commit: everything still compiles
bin/check --pkg <dir>     # the package you changed: vet, lint and its race tests
bin/check                 # the whole gate; CI also sets Z0_WEB=1, so the web package is never skipped
```

[docs/contributing.md](docs/contributing.md) says what each step checks and which tools it needs. What z0 promises not to break is
[docs/stability.md](docs/stability.md); a change that a user can see has a line in [CHANGELOG.md](CHANGELOG.md).

## Sign your commits off

z0 uses the [Developer Certificate of Origin](https://developercertificate.org/), and no contributor license agreement. By a
`Signed-off-by` line you state that you may submit the work under the license of this repository:

```sh
git commit -s
```

The line carries the name and the email of the commit's author. CI refuses a pull request in which a commit that is not a merge has
none. To add it to the commits of your branch, run `git rebase --signoff main`.

Work made with an AI assistant is welcome. You sign it off, so you have read it and answer for it.

## License

Contributions are accepted under the [Apache License 2.0](LICENSE), the license of this repository.

## Conduct

This project follows the [Contributor Covenant 2.1](CODE_OF_CONDUCT.md). Report unacceptable behaviour to charlie@agentum.cloud.
