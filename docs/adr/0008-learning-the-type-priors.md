# 8. Learning the type priors from labeled runs

Date: 2026-11-29

## Status

Accepted

## Context

The type priors are field intuition (ADR 0001). A deploy starts at 0.90 and
a feature flag at 0.80. Nothing measured them. The round 3 plan asked us to
learn them from platform-mcp's incident gym, because every gym run has a
known cause. It also asked for the benchmark before and after.

The gym has 23 recordings in three groups. The tuning set and the first
held-out set shaped the cascade rules. The second held-out set judged them.
None of them has been used for the priors yet.

## Decision

- `incident priors fit` reads labeled runs (`incident-cli/labeled-runs/v1`).
  Each run lists the candidates the ranking saw, and marks the causes.
- A built-in prior p becomes a Beta(m·p, m·(1−p)) belief, where m is
  `--strength`, 10 by default. So the built-in prior counts as m labeled
  candidates. Each labeled candidate of that type then adds one cause or one
  non-cause. The learned prior is the mean of the result. The output also
  shows the central 90% of the belief.
- The unit is the candidate, because the prior scores one candidate at a
  time.
- A type with no labeled candidates keeps its built-in prior, and the output
  says so.
- `investigate --priors` and the benchmark's `-priors` read the file the fit
  writes. The built-in priors stay the default.
- platform-mcp's `gym replay --labels` marks each candidate with its
  grader's rule. We fitted on the tuning and first held-out sets (15 runs)
  with strength 10. We pushed the file with predictions in platform-mcp
  2ced058, before any replay used it. The second held-out set (8 runs) and
  the synthetic benchmark test it.

## Results

The fit on 15 runs:

| type | built-in | candidates | causes | learned | 90% range |
|------|----------|------------|--------|---------|-----------|
| deploy | 0.90 | 12 | 3 | 0.545 | 0.372 to 0.714 |
| feature_flag | 0.80 | 6 | 0 | 0.500 | 0.300 to 0.700 |
| config_change | 0.85 | 1 | 1 | 0.864 | 0.669 to 0.982 |
| metric_anomaly | 0.55 | 114 | 31 | 0.294 | 0.229 to 0.363 |

The gym never made an alert, scaling, infra or external event. The chaos runs
are the answer key, so the baseline never sees them. Those types kept their
built-in priors.

In the gym, no rank moved in any group. The second held-out set still had
the cause first in 7 of 8, and in the top three in all 8. After the test we
also tried strength 2 and 50. No rank moved there either. The scores moved
together. In the one miss, the harmless flag fell from 0.679 to 0.606, and
the cause fell from 0.377 to 0.343. The cascade pass and the service relation
decide the gym's ranks. The prior is only 30% of the relevance blend.

On the synthetic benchmark (4000 trials, seed 7), precision@1 fell:

| priors | exact-service match | dependency graph |
|--------|---------------------|------------------|
| built-in | 0.809 | 0.813 |
| learned, strength 50 | 0.799 | 0.804 |
| learned, strength 10 | 0.780 | 0.785 |
| learned, strength 2 | 0.760 | 0.765 |

After the test, we changed one type at a time to the strength 10 value:

| changed | exact-service match | dependency graph |
|---------|---------------------|------------------|
| deploy only, 0.545 | 0.765 | 0.769 |
| config_change only, 0.864 | 0.808 | 0.812 |
| feature_flag only, 0.500 | 0.822 | 0.827 |

The deploy prior caused all of the drop, and more. In the gym, most deploys are
distractions we planted. In the benchmark, 70% of the causes are deploys. The
learned deploy prior fell below config_change, and below the built-in infra
and scaling priors, which the gym never saw. The flag prior helped, because
neither set has a flag that causes anything.

The predictions in 2ced058:

- Held-out-2 keeps every rank. This held.
- The fitted sets keep their ranks, but two scenarios may move up. None
  moved.
- The benchmark drops for both models, to between 0.60 and 0.75. It dropped,
  but only to 0.780 and 0.785. We expected the prior to matter more. In most
  trials the cause also wins on service and on time.

## Consequences

- The built-in priors stay the default. A fit on the gym learns the mix of
  scenarios we wrote. It does not learn how often each type causes incidents
  in production.
- The gym cannot measure the type priors yet. No rank moved for any strength
  from 2 to 50. To test priors, the gym needs scenarios where the type decides
  the rank. One example is two changes on the faulty service, a minute apart,
  where only one is the cause.
- Each labeled set teaches its own base rates. The gym's flag value also
  helped the benchmark, because both sets have only harmless flags. Its deploy
  value hurt, because the two sets disagree about deploys.
- A team with postmortems can fit on its own incidents. Those are a real
  sample of what happens to it. The labeled runs format is simple to write
  from a postmortem list. Such a fit should cover every type that matters. A
  type the runs never saw keeps its built-in prior, which is a rough rank, not
  a rate.
- The fit counts candidates. In the gym, every anomaly on the faulty service
  counts as a cause, so one incident can add several. A count per incident
  would weigh incidents equally, but the prior scores candidates, not
  incidents.
- The round 3 plan assumed the gym's runs could replace the hand-tuned
  numbers. On these runs they cannot.
- The benchmark test pins both runs as hit counts. platform-mcp's gym test
  pins the ranks with the learned priors. A change that moves either
  fails CI.

## Later: scenarios where the type decides

platform-mcp's ADR 0006 added eight gym scenarios where the type decides the
rank. In each one, a deploy and a config change hit the same service, 10 or
60 seconds apart, and only one is the cause. They were pushed with
predictions before they were recorded, and 15 of 16 held.

Five of the eight ranks moved between the built-in and the learned priors.
The learned priors put the config change first in all eight. With the
built-in priors, a deploy outranks a config change up to 23 seconds newer.
With the learned ones, a config change outranks a deploy up to 153 seconds
newer. The set is balanced, so it cannot say which priors are right. But it
shows how much timing a learned prior can override. The built-in priors stay
the default.
