# Labeled runs and priors files

`incident priors fit` reads labeled runs and writes a priors file.
`incident investigate --priors` reads the priors file. Both formats are
versioned by their `schema` field.

## Labeled runs (`incident-cli/labeled-runs/v1`)

```json
{
  "schema": "incident-cli/labeled-runs/v1",
  "runs": [
    {
      "id": "checkout-bad-deploy",
      "group": "tuning",
      "events": [
        {"id": "deploy-checkout-7e4a74", "source": "deploy", "service": "checkout", "cause": true},
        {"id": "flag-inventory-1b2c3d", "source": "feature_flag", "service": "inventory", "cause": false}
      ]
    }
  ]
}
```

- `id` must be unique in the file.
- `group` is optional. `--groups` picks the runs to fit, so the others can test
  the result.
- `events` should list every candidate the ranking saw, and not only the
  cause. A candidate that was not the cause is the evidence that lowers a
  prior.
- `source` must be one of the sources incident-cli knows. More than one event
  in a run can be a cause. In the gym, every anomaly on the faulty service
  counts.

## Priors (`incident-cli/priors/v1`)

```json
{
  "schema": "incident-cli/priors/v1",
  "priors": {"deploy": 0.5455, "metric_anomaly": 0.2944},
  "fit": {
    "strength": 10,
    "runs": 15,
    "groups": ["tuning", "held-out"],
    "sources": [
      {"source": "deploy", "base": 0.9, "events": 12, "causes": 3, "learned": 0.5455, "low": 0.3719, "high": 0.7142}
    ]
  }
}
```

- `priors` replaces the built-in prior for each source it names. Every value
  must be from 0 to 1. Sources it leaves out keep the built-in prior.
- `fit` records how the priors were learned. `investigate` does not read it.
  `low` and `high` bound the central 90% of the belief after the update.
- Every number is rounded to four places. The runs do not support more, and
  rounding keeps the file the same on every machine.

## Changing the formats

Adding an optional field keeps the version. Renaming or removing a field, or
changing what one means, needs a new version.
