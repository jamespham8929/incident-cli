# 7. Where a shift is added

Date: 2026-11-29

## Status

Accepted

## Context

The cascade pass (ADR 0006) walks from the paged service to the deepest
broken dependency. platform-mcp's gym then tested it on ten held-out
incidents. It named the cause first in 5 of 10. Four misses went one service
too deep.

A caller measures each call. The gym's queries file a caller's wait on
inventory under inventory, as `upstream_p99_latency:inventory`. When tc slows
checkout's network, checkout's requests to inventory are slow too. So
inventory looks broken, and the walk goes past checkout to inventory.

The shift in each hop showed where the delay came from. These are mean
latencies at the page, minus the baseline.

| fault on | frontend's wait on checkout | checkout's handlers | checkout's wait on inventory | inventory's handlers |
|----------|-----------------------------|---------------------|------------------------------|----------------------|
| inventory | +0.433s | +0.433s | +0.433s | +0.000s |
| checkout | +0.938s | +0.511s | +0.511s | +0.000s |

With the fault on inventory, checkout's handlers are as slow as frontend
sees them. The delay passes through checkout. With the fault on checkout,
frontend waits 0.427s longer than checkout's handlers take. That part is
added on the hop into checkout. checkout also waits 0.511s longer on
inventory than inventory's handlers take. So checkout adds delay on both
sides of itself.

The p99 queries could not show this. The service's buckets jump from 0.5s to
1s, and 0.51s and 0.94s both read about 0.995s.

## Decision

- An anomaly query can say it is the callers' view of another query, with
  `caller_view_of`. `upstream_mean_latency` grouped by the called service is
  the callers' view of `mean_latency` grouped by service. Both must be
  health queries, and the loader checks that the other query exists.
- For each service and pair, the pass reads two shifts from the anomalies
  before the page. One is what the callers see, and one is what the
  service's own handlers see. A service with no anomaly on its own side
  counts as no shift there.
- A hop adds a shift when the part the callers see and the handlers do not
  is at least `LinkShare` of what the callers see. The default is 0.25.
- When the walk is at a service that adds a shift on the hop in from its
  callers, and the hop out to a dependency adds one too, for the same
  measure, the walk stops. That service is the frontier, and its relation
  says it "adds to mean_latency on both sides of itself".
- The dependency's caller-side anomalies are scaled by `ExplainedFactor`,
  with the reason "measured by checkout, which adds this shift itself".
- `LinkShare` set to 0 turns the check off. Without `caller_view_of` queries
  nothing changes.

The pair should be a mean. A quantile from coarse buckets can read the same
on both sides, or jump a bucket on one side only.

## Consequences

- On the gym's 15 recordings, top-1 went from 10 of 15 to 12 of 15. Both
  checkout-latency scenarios now pass. Nothing that passed before failed.
  All 15 shaped this rule now, so platform-mcp needs a new held-out set to
  judge it.
- platform-mcp's ADR 0005 judged it on eight new incidents. They were pushed
  with predictions before they were recorded, and this code did not change
  while they were scored. The cause ranked first in 7 of 8, and every
  prediction held. The miss was a harmless flag on checkout one minute
  before the delay, the trade ADR 0006 accepted.
- In the gym, a fault on a service leaves its handlers with about half of
  the shift its callers see. A fault below it leaves them with all of it. So
  `LinkShare` has room on both sides. A service that calls its dependency
  three times for each request would sit on the line, because its handlers
  would hold three delays and its callers four.
- The gym replaced its p99 latency queries with the means. At first we added
  the means next to the p99 queries. That doubled the latency symptoms, and
  they crowded the top three. In inventory-latency-inventory-flag the cause
  fell out of it. With the means alone, the top three is as good as before or
  better. One query per measure on each side is enough.
- frontend-latency still misses. Only one hop is slow there, frontend's calls
  to checkout. A delay in frontend's network and one in checkout's look the
  same, and nothing measures frontend's callers. A load balancer's metrics
  would.
- checkout-timeout-config still misses. checkout's short timeout fails its
  calls to inventory, and checkout passes the errors on. Its callers see the
  errors its handlers report, so it adds nothing on the way in. The same
  pattern comes from a fault in inventory's network. A second caller of
  inventory would tell the two apart.
- The rule trusts the graph and the pairing. A caller view grouped by the
  wrong label, or a mean over different routes on each side, can make a hop
  look like it adds a shift.
- The synthetic benchmark has no metric anomalies, so its numbers did not
  move.
