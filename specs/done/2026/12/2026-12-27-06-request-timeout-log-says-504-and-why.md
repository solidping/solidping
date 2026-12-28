---
model: opus
effort: medium
---

# A request that runs out of time is logged as "Database too slow, answering 503", and nothing says what it was waiting for

GitHub Issue: https://github.com/fclairamb/solidping-business/issues/248 (point 1)

## Source

A daily log review. A request reached the 30 s budget of the server: the client got a 504, while the log said "Database too slow, answering 503". No other line said whether a query was running or whether the request waited for a connection, so the stall could not be explained.

The report is right about both. 57c8de96d (#1875) only fixed the neighbouring case: a client that disconnects is recorded as 499, not 504.

## Problem

- `RequestTimeout` (`server/internal/middleware/timeout.go`) puts a deadline on the request context, answers the 504 when it expires, and logs nothing.
- The handler gets `context.DeadlineExceeded` from that same context and calls `WriteInternalError` (`server/internal/handlers/base/base.go:349`). `TransientDBErrorKind` (`base/transient.go`) reads it as a slow database, so the WARN announces a 503 that `timeoutWriter` drops.
- **The answer is a race.** When the handler returns quickly after the deadline, it can write before the middleware claims the response: the client then really gets the 503. The status must not depend on who wins.
- **Client gone.** With the request context canceled, an error that wraps `context.Canceled` is not transient, so `WriteInternalError` writes a 500 (Sentry already filters it, `ctxerr.CallerCanceled`). An error that is transient by itself (a socket timeout or a 57014 caused by the cancellation) logs "Database too slow". Both are wrong: nobody is there, and the middleware records a 499 unless it loses the same race.
- **Nothing to diagnose with.** `sloghook` only logs a query once it ends (`AfterQuery`), and the pool state is only in the Prometheus collector (`prommetrics/db_collector.go`).

## Why a spec

- *Fix plus test over ~4 source files or ~150 changed lines*: the timeout middleware, the error funnel, the query hook, a per-request tracker and the wiring in `app/server.go`, plus their tests.

## Proposal

### 1. One status, whoever answers

In `WriteInternalError`, before the transient test, look at `req.Context().Err()`. Only when `err` is transient or wraps `context.Canceled` / `sql.ErrTxDone` (the echo of the ended context):

- `DeadlineExceeded`: answer 504 `REQUEST_TIMEOUT` with the body of the middleware (share the constant for the title and the default detail). No "Database too slow" line, no Sentry event.
- `Canceled`: answer 499 without a body, no WARN, no Sentry event. Move `statusClientClosedRequest` to `base` so that both packages use one constant.

Any other error on an ended context (a real bug) keeps today's 500 and its Sentry event. A transient error on a live context keeps today's 503 and its WARN: a handler's own shorter deadline and the driver's read timeout are exactly that case.

### 2. One log line per 504, written by the middleware

`RequestTimeout` logs `Request timed out, answering 504` at WARN whenever a 504 is what the client gets for an expired budget, whether the middleware or the handler wrote it (make `timeoutWriter` remember the status the handler committed). Never for a 499, and not for a response the handler had already committed with another status. Exactly one line per request, also when the handler never returns.

Attributes: `method`, `path` (as the current line does), `elapsed`, `budget`, and:

- the statements of this request: `statements_running`, `statements_done`, and for the oldest one still running `statement_operation`, `statement_table` and `statement_elapsed`;
- the pool: `pool_open`, `pool_in_use`, `pool_idle`, `pool_max_open`, `pool_wait_count`, `pool_wait_duration` (`sql.DB.Stats()`, read when the line is written).

**Never the SQL text**: bun's `event.Query` has the arguments inlined. The operation and the table name are enough.

### 3. Tracking the statements

- A small tracker (mutex, safe for concurrent queries of one request) that `RequestTimeout` puts on the context. `sloghook.QueryHook` registers the statement in `BeforeQuery` and removes it in `AfterQuery`. No tracker on the context (jobs, workers): nothing happens, no allocation.
- Read the operation and the table in `BeforeQuery`: the event must not be read from the middleware's goroutine while bun writes to it.
- `BeforeQuery` runs before `database/sql` takes a connection. "Running" therefore includes the wait for one: say so in the tracker's doc comment. `pool_in_use` = `pool_max_open` is what tells the two apart.
- Give `RequestTimeout` the pool as a function (`func() sql.DBStats`, nil: the pool attributes are left out), wired in `buildMainGroup` (`internal/app/server.go`) and called only when a line is written.

### 4. Docs

`web/docs/docs/configuration/database.md` describes the 503 around `SP_DB_READ_TIMEOUT`: add a sentence on the 504 line and how to read its pool attributes, with the "Since" convention if it needs a version.

## Tests

- `base_test.go`, a table on `WriteInternalError`: context expired with `DeadlineExceeded`, with a socket timeout and with 57014: 504, `REQUEST_TIMEOUT`, no WARN, no Sentry event. Context canceled with `context.Canceled`, a socket timeout, 57014 and `sql.ErrTxDone`: 499, empty body, no WARN. Live context with `DeadlineExceeded`: still 503 and its WARN. Expired context with an unrelated error: still 500 and one Sentry event.
- `timeout_test.go`: a handler that never returns, and one that calls `WriteInternalError` as soon as the context ends: both 504 with exactly one line. Client gone: 499 and no line. Handler that committed a 200 before the deadline: no line. A fast request: no line.
- The line of a request blocked in a statement gives `statements_running=1`, the operation and the table. A request that waits outside the database gives 0. A request that waits for the only connection of a pool shows the pool as full.
- The tracker under `-race` with concurrent queries, and with a statement that ends after the line was written. The arguments of a query never appear in the line.
- The tests must not swap `slog.Default()` under `t.Parallel()`: inject the logger.

## Out of scope

The cause of the stall that was reported: this makes the next one explainable. Cancelling the handler's goroutine is not possible either.

## Closing the issue

This spec covers point 1 of fclairamb/solidping-business#248. The implementing PR body **must** carry `Closes fclairamb/solidping-business#248`. When the spec is archived to `specs/done/`, verify the issue is closed and, if not, close it by hand:

    gh issue close 248 --repo fclairamb/solidping-business --comment "Implemented by <PR or commit>; spec: <archived spec path>"
