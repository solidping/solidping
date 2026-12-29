# Result script: JavaScript on top of a check's result

## Why

JSONPath assertions judge one value against one constant. Two needs go past
that: rules an assertion cannot express (compare two values, warn before
failing, keep a computed metric), and passive checks, where a heartbeat's data
is stored but never judged. A `js` check covers neither: it probes by itself
and cannot see what a heartbeat, an email or an MQTT listener received.

## What

An optional `resultScript` key in the config of any check, active or passive.
The script runs on the result, like the assertions do.

- It reads `value` (the payload parsed as JSON), `body` (the raw payload) and
  `result` (`status`, `durationMs`, `metrics`, `output`), all read-only.
- It returns `true`, `false`, or `{ status, output, metrics }`.
- Nothing returned, an exception, an unknown status or a timeout is an `error`.

## Rules

1. The script runs only on `up` and `warning`, and can only keep or worsen the
   status. Turning a failure into a success is what `inverted` is for, and it
   applies after the script.
2. It never runs on the evaluation rows of a passive check: silence stays judged
   by the period. A `warning` signal counts as received.
3. It computes, it does not probe: no `http`, socket, browser, sub-check, `env`
   or secret.
4. A check has JSONPath assertions or a script, never both: one place holds the
   rule. Allowing both later breaks nothing, forbidding it later would. Status
   code, header and body text rules still combine with a script.
5. A result the script could not judge is never recorded as `up`.

## Where it runs

| Source | Runs in | `value` / `body` |
|---|---|---|
| Active check | the worker or the private location's agent, once, after the retries | HTTP body, MQTT message in subscribe mode, else `null` |
| `mqtt-listen` | the worker running the broker check, at the end of its run | the last message of the run |
| `heartbeat` | the server, on the beat | `value` = the data sent |
| `email` | the server, on reception | `body` = the preview of the message |

Not supported: `js`, plugins, types that run in slices (`crawl`), synthetic
types. `supportsResultScript` in the check types tells the clients.

## Limits

- 16 KB of script, 1 s per run, 16 KB of output and metrics, the memory limit
  of the js checks (a child process each).
- 4 scripts at once per process, 10 s of waiting for a turn. Then an active
  result is an `error`, a beat gets a `503` with `Retry-After`.
- Heartbeats with a script: 1 per second on average, bursts of 30, then `429`.
  Whoever holds the token decides how many beats arrive.
- Listening checks: one run per check and per run of the broker check, 15 s in
  total.

## Storage

`output.resultScript` = `{ status, durationMs, output }`. When the status got
worse, `output.error` is the script's `output.error`, else `output.message`,
else a default sentence. The script's metrics join the check's own and never
replace one. No migration.

## Agents

An agent older than v0.81 ignores the key. The server sees an `up` or `warning`
without `output.resultScript` and records an `error` that asks to update the
agent. Results of a run started before the check's last edit are let through.

## Not done

- A "Test" button that runs the script on the last result.
- `env` and secrets in a result script.
