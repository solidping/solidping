---
model: opus
effort: high
pr: own
automerge: false
---

# A hostile check target can crash the shared check worker

## Problem

From security advisory GHSA-j5fh-2wp7-grw3.

**Severity: High.** Triggered by any member who can create or edit checks (`user` role) and points one at a server they control, or by whoever controls a server that is already monitored. With the default node role (`all`, `server/internal/config/config.go:3022`) the check worker shares its process with the API, so a crash stops monitoring, alerting, the API and the status pages for every organization. The check is still scheduled after the restart, so it can repeat.

`runCheckerGuarded` (`server/internal/checkworker/worker.go:2068`) recovers a panic only in the goroutine that calls `checker.Execute`. Two things escape it: a panic in a goroutine started by a protocol library, and a fatal out of memory of the Go runtime. Five checkers let the target cause one of them:

- **RDP**: `(*X224).recvData` (`server/third_party/grdp/protocol/x224/x224.go:351`) slices past the 3-byte header without a length check, in the read loop goroutine started at `server/third_party/grdp/protocol/tpkt/tpkt.go:76`. No recover there: `Emitter.RecoverWith` has no caller. Only with a username and password set.
- **ClickHouse**: clickhouse-go v2.53.0 allocates from the column count sent by the server (`lib/proto/block.go:193`), in its own goroutine (`conn_process.go:34`).
- **MySQL / MariaDB**: go-sql-driver v1.11.0 `readColumns` (`packets.go:738`) allocates from the column count sent by the server. The default query reaches it.
- **Redis**: go-redis v9.24.1 allocates the handshake reply's map from the size announced by the server.
- **FTP**: with a `path`, `conn.List` (`server/internal/checkers/checkftp/checker.go`) keeps every entry, with no limit and no deadline. The goroutine the worker abandons at the timeout keeps reading and growing.

Checked against main at `c5bda18ac`, with the real checkers and a local fake server: the process dies for RDP, ClickHouse and MySQL, and Redis allocates memory in proportion to the announced size. FTP was established by reading the code.

A `js` check reaches the same code: its script runs in a child process, but its RDP sessions and sub-checks are served by the worker process (`server/internal/checkers/checkjs/isolation.go`).

## Proposal

1. **Isolate the ClickHouse, MySQL, Redis, FTP and authenticated RDP runs from the worker process.** Run them in a child process of the same binary, with a memory limit, killed at the timeout, like `js` scripts (`checkjs/isolation.go`, `isolation_child.go`). Extract what both need into a shared package instead of copying it.
   - Hook it where every caller passes: the worker, the check test endpoint, and the sub-checks and RDP sessions of a `js` script. A caller that still runs one of these checkers in-process is a hole.
   - The egress guard, the allowlists, the Unix socket rules and the tunnels must keep the same effect. Dialing in the parent and handing the connection to the child keeps those rules in one place.
   - Secrets reach the child over its stdin, never its arguments or environment.
   - A child that dies or exceeds its memory gives an `error` result with a clear message ("the server's reply made the check fail"), not a missing result.
   - Measure the cost with `make bench-checks` before and after and put the numbers in the PR. If one child per run is too expensive, keep a few long-lived children, and run a check again alone in a fresh child when the shared one dies, so that one hostile target does not fail its neighbours' checks.
2. **Fix the vendored RDP library as well**, since browser-like sessions keep long-lived connections:
   - check lengths in `recvData` and in the other parsers fed by the read loop (`tpkt`, `x224`, `t125`, `sec`, `pdu`, plugins);
   - recover in every goroutine the library starts, and turn the panic into the `error` event.
3. **FTP**: set a deadline from the check's timeout on the control and data connections, and stop reading the listing after a fixed size.
4. **Sweep the other checkers** for the same two patterns: a library goroutine without recover, and an allocation from a size the target sends. Minecraft Java (minequery v2.5.0 `ping_17.go:2055`) reserves a buffer from the announced length: bound it too. List in the PR what was checked.
5. Docs: a line in the security or checks documentation if the child process changes what an operator sees (process list, memory settings).

## Tests

- For RDP, ClickHouse, MySQL, Redis and FTP: a local fake server sends an oversized or truncated reply, and the check runs the way the worker runs it. It must return a non-`up` result within its timeout, and the process must survive. Each fails before the fix. Run the crash cases in a subprocess, so that a regression fails one test and not the whole package.
- Positive control for each: the same fake server with a well-formed reply still gives `up`, with the same metrics and output as before.
- The same RDP and MySQL cases through a `js` check (RDP session, sub-check).
- The egress guard still refuses a private address for each isolated type, and an allowed address still works.
- RDP library: unit tests of the parsers with empty and truncated packets return an error.
- FTP: an endless listing stops at the limit, and no goroutine is left reading after the timeout.

## To verify

- What the check worker does with a job whose process died: whether its lease expires and the same check runs again immediately.
- Whether newer releases of the three database drivers already bound these sizes. An upgrade is welcome but does not replace the isolation.
