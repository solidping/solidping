---
sidebar_position: 7.5
title: Worker Sizing
---

# Worker Sizing

Every check runs on a **runner**: a slot in a worker's pool. A worker has
`SP_SERVER_CHECK_WORKER_NB` runners (25 by default), and
`SP_SCHEDULING_FAST_LANE_RESERVED` of them (5 by default) are kept free for
fast checks, so that a slow check never blocks them. Fast checks may use every
runner, the reserved ones included. Right-sizing means giving
each region enough runners for its load, and not many more.

## Why it matters

- **Too few runners, and checks start late.** When more checks are due in the
  same second than there are free runners, the extra ones wait in line. Their
  start delay grows, a check every 30 seconds may in fact run every 40, and an
  outage is noticed later than it should be.
- **Too many runners, and the worker can use too much memory.** An idle runner
  costs almost nothing, but every runner can be busy at the same time. A busy
  runner holds a response body, a TLS handshake or a browser page in memory,
  up to several MB for the heaviest checks. A pool much larger than the load
  lets a burst of slow checks run all at once, and that peak of memory can push
  the worker past its memory limit, where the system kills it.

## How SolidPing sizes a region

Once a day, the scheduling review looks at each region:

1. It builds the load of every second of the hour: how many runners the
   region's checks keep busy, from the time each check usually takes.
2. It spreads the checks that start together, moving a few of them by a few
   seconds, so the busiest seconds get lighter.
3. It compares the busiest second with the runners of the region's live
   workers, and the busiest second of the slow checks alone with the runners
   left once the fast-check reserve is set aside.

The recommended number of runners holds **twice** the busiest second, and
twice the slow-check peak beside the fast-check reserve, so the load can double
before it runs short. A region is only flagged once its busiest second goes
past **70 %** of the runners, though, so a region with fewer runners than
recommended but under 70 % is still right-sized. The region gets one of these
verdicts:

| Verdict | When | What to do |
|---|---|---|
| Needs more capacity | The busiest second uses more than 70 % of the runners, or the slow checks use more than 70 % of the runners left to them. A high start delay alone does not count: more runners would not shorten it | Raise `SP_SERVER_CHECK_WORKER_NB` if the host has the memory for it, otherwise add a worker |
| Over-sized | The region has more than twice the recommended runners | Lower `SP_SERVER_CHECK_WORKER_NB` to the suggested value, or remove a worker when the others can carry the load alone |
| Right-sized | Neither of the above | Nothing |
| Unknown | No live worker serves the region, or one did not report its pool (a worker or an agent of an older version) | Check the region's workers |

A private location is sized the same way: its agents report their pool
(`SP_SERVER_CHECK_WORKER_NB` and `SP_SCHEDULING_FAST_LANE_RESERVED` of the
agent) when they connect, and they keep the fast-check reserve the same way a
server's worker does. A private location belongs to one organization, so the
capacity page shows it with its organization, and two organizations with a
location of the same name get a row each.

SolidPing never changes the pool or the number of workers by itself: the pool
is read at start, and the number of workers belongs to whatever runs them.

## Where to see it

- **Dashboard, Server, Capacity** (super admins): each region's verdict and
  advice, its workers and runners, the busiest second against the 70 % warning mark,
  the start delay, the load over the hour and the busiest seconds. The figures
  are computed when the page opens and refresh every minute.
- **A banner** on every page for super admins when the last daily review found
  a region that needs more capacity, or one whose workers can lose a whole
  worker.
- **Prometheus**: `solidping_region_check_capacity`,
  `solidping_region_check_peak_busy`, `solidping_region_check_load_peak_ratio`
  and `solidping_region_sizing_verdict` (1 needs more, -1 a worker can go,
  0 otherwise). Alert on `solidping_region_sizing_verdict == 1`.
- **API**: `GET /api/mgmt/scheduling/review` (the review run now, nothing
  written) and `GET /api/mgmt/scheduling/review/last` (the verdicts of the last
  daily review).

## Settings

| Variable | Default | Effect |
|---|---|---|
| `SP_SERVER_CHECK_WORKER_NB` | `25` | Runners of each worker. Also editable in Server, Performance; the env var wins. Read at start |
| `SP_SCHEDULING_FAST_LANE_RESERVED` | `5` | Runners of each worker kept for fast checks |
| `SP_SCHEDULING_REVIEW_APPLY_SPREAD` | `true` | `false` makes the daily review report the moves it would make, without making them |
| `SP_SCHEDULING_REVIEW_PEAK_RATIO` | `1.5` | A second is crowded above this multiple of the region's average load |
| `SP_SCHEDULING_REVIEW_MAX_MOVES_PERCENT` | `2` | At most this share of the movable checks moves in one review |

## Check processes

The database checks (ClickHouse, Kafka, MongoDB, MySQL, Oracle, PostgreSQL,
Redis, SQL Server), the FTP check and the authenticated RDP sessions do not run
in the worker itself. Each run gets a child process with a memory limit, so a
target that sends a malformed or oversized reply can only end its own check:
that check reports `error`, and the others carry on.

In a process list they appear as `solidping-check-<type>` (for example
`solidping-check-redis`). An idle one is reused by the next checks of its type,
at most four per type are kept, and one that has nothing to do ends after two
minutes. A child opens no connection of its own: the worker does it, with the
[egress rules](/configuration/egress-policy) and the tunnels of the check.

Each process takes a few tens of MiB, shared in part with the worker. Under a
container memory limit, leave room for as many of them as checks of these types
run at the same time.

| Variable | Default | Effect |
|---|---|---|
| `SP_CHECK_MEMORY_LIMIT_MB` | `128` | Memory limit of a check process, in MiB (minimum 32). An RDP session gets what its desktop needs on top |
| `SP_JS_CGROUP` | unset | Linux: a delegated cgroup v2 directory, shared with the [script processes](/features/javascript-checks#process-isolation). Each check process gets a sub-cgroup of it with `memory.max` set |

Set them on every worker and private-location agent. The isolation itself
cannot be turned off.
