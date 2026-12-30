# How we would like patches made

## Size and scope of a fix

- Fix the root cause in the shared helper when several call sites have the same fault, otherwise change
  only the faulty function. No refactoring next to it.
- Keep the API compatible: JSON is camelCase, errors are `{title, code, detail}`.
- Never edit a database migration that is already in the tree: add the next one, for SQLite and PostgreSQL.
- No new dependency.

## Code style

- Follow `AGENTS.md` and `server/AGENTS.md`. Go is formatted with `gofmt` and checked by `.golangci.yml`:
  fix a finding in the code, do not add an exception.
- Few comments, only where the code is not obvious.

## Tests

- Add a regression test that fails without the fix, next to the code (`*_test.go`, `testify/require`,
  `t.Parallel()`, table-driven when there are several cases). A test that asserts an absence needs a
  positive control.

## Commit message

- Against `main`, a conventional commit: `fix(egress): refuse ...`.
- Use `acme` in fixtures and examples, never a real company.
