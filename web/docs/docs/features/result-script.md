---
sidebar_position: 24
title: Result script
description: Judge the result of any check, active or passive, with a few lines of JavaScript.
---

# Result script

*Since v0.81.*

A result script is JavaScript that runs **on top of a check's result**. It works
like a [JSONPath assertion](./check-types.md#httphttps), for the rules an assertion
cannot express: compare two values, compute a rate, give a warning before the
failure, keep a number to draw as a chart.

It runs on active checks (HTTP, MQTT, TCP...) and on passive ones
([heartbeat](./check-types.md#heartbeat), email reception,
[MQTT listening](./check-types.md#mqtt-listening)). To probe something yourself,
write a [JavaScript check](./javascript-checks.md) instead.

## Write one

Open the check, go to **Advanced**, then **Result script**. This one fails when
the queue holds 100 messages or more:

<!-- test: queue -->
```js
return value.queue < 100;
```

This one gives a warning first, says why, and keeps the number as a metric:

<!-- test: temperature -->
```js
var status = "up";
if (value.temperature >= 90) {
  status = "down";
} else if (value.temperature >= 75) {
  status = "warning";
}

return {
  status: status,
  output: { message: "The boiler is at " + value.temperature + " °C" },
  metrics: { temperature: value.temperature }
};
```

Through the [API](/api), the `sp` CLI or [config as code](./config-as-code.md),
the script is the `resultScript` key of the check's `config`:

```yaml
checks:
  - slug: nightly-backup
    type: heartbeat
    period: 24h
    config:
      resultScript: |
        return value.files > 0 && value.sizeMb > 100;
```

The backup job then sends its numbers with the beat:

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"files": 1204, "sizeMb": 830}' \
  https://solidping.io/api/v1/heartbeat/acme/nightly-backup
```

## What the script reads

| Global | Content |
|---|---|
| `value` | What was received, parsed as JSON. `null` when it is not JSON |
| `body` | The same as text, up to 1 MiB. `null` when the check has none |
| `result` | The check's own result: `status`, `durationMs`, `metrics`, `output`, and `bodyTruncated` when there is a body |

What `value` and `body` hold depends on the check:

| Check | `value` and `body` |
|---|---|
| HTTP | The response body |
| MQTT that reads a topic | The message |
| MQTT listening | The last message received since the previous run of the broker check |
| Heartbeat | `value` is the data sent with the beat, `body` is `null` |
| Email reception | `body` is the start of the message. The sender and the subject are in `result.output` |
| The others | `null`: use `result.output` and `result.metrics`, as shown on the check's page |

They are read-only. `console.log`, `base64` and `sleep` work as in a
[JavaScript check](./javascript-checks.md). There is no `http`, no socket, no
browser and no secret: a result script only computes.

## What it returns

| Returned | Effect |
|---|---|
| `true` | The status stays |
| `false` | The check is down |
| `{ status, output, metrics }` | Every key is optional. `status` is `up`, `warning`, `down` or `error` |
| Nothing or anything else, an exception, a script that takes too long | The check is in error |

- The script can only make the status **worse**. It runs on a result that is up
  or in warning, never on a failure. To expect a failure, use
  [Inverted result](./check-types.md#inverted-result), which applies after the script.
- A check has either JSONPath assertions or a script, not both: move the assertions
  into the script. Status code, header and body text rules still work with a script.
  They run first, and a failure there skips the script.
- `output.message` is the reason shown when the status gets worse.
- The run is stored in the result's output, under `resultScript`. Metrics join
  the check's own, which they never replace.
- On a passive check, the script judges what arrives. **Silence is still judged
  by the period**: a beat with a warning counts as received.

## Limits

- 16 KB of script, 1 second per run, 16 KB of returned output and metrics.
- A heartbeat check with a result script accepts one beat per second on average,
  with bursts of 30. A beat over that gets a `429` and is not recorded.
- An email check with a result script has the same limit. An email over it is
  recorded as an error that says so, and its script does not run.
- An organization runs at most 2 result scripts at once per server process, and
  20 more results can wait up to 10 seconds for their turn. A heartbeat over that
  gets a `503`, is not recorded and can be sent again. Any other result is
  recorded as an error. An agent of a private location runs 4 scripts at once,
  with no limit on how many wait.
- An MQTT listening check runs its script once per run of its broker check, on
  the last message.
- JavaScript checks, plugins and crawl checks have no result script.
- On a [private location](./private-locations.md), the agent must run v0.81 or
  later. An older one would not run the script, so its successful results are
  shown as errors that ask to update it. The ESP32 agent does not run scripts.
