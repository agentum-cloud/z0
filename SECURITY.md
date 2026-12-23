# Security policy

## Report a vulnerability

Report it privately: open the repository's **Security** tab and choose **Report a vulnerability**. Please do not open a public issue
or pull request for it.

Say what an attacker can do, and how: the version, the declaration or the policy rows involved, and the requests that show it. A failing
test is the best report.

We answer within 7 days that we have it, then say whether we accept it and what comes next. We promise no date for a fix. When a fix is
out, we publish an advisory that credits you, unless you ask us not to.

## Supported versions

The latest release only. Before v1.0.0 a fix comes in a new release, not in an older line.

## Scope

- The root module, `cmd/z0` and the modules in `contrib/`, used as their documents say.
- What z0 defends against and what it does not is [docs/threat-model.md](docs/threat-model.md). A claim of that page that does not hold is a
  vulnerability; a limit that page or the document of the part states is not, though a better idea is welcome as
  an issue.

The applications in `examples/` show how to use z0 and are not supported in production. A hole there that comes from z0 itself, or that
teaches an unsafe use, is in scope.
