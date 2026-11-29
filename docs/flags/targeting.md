# Flags and targeting

A feature flag profile holds one JSON document in the **AppConfig feature flag format**, extended with an
optional `_openflags` block per flag. AppConfig ignores unknown keys, so documents stay portable.

```json
{
  "version": "1",
  "flags": {
    "new_checkout": {
      "name": "New checkout",
      "description": "Redesigned checkout flow",
      "attributes": {
        "color": {"constraints": {"type": "string", "enum": ["red", "blue"]}}
      },
      "_openflags": {
        "defaults": {"dev": {"enabled": true}},
        "rules": [
          {"id": "staff", "type": "force", "condition": {"email": {"$regex": "@corp\\.com$"}},
           "value": {"enabled": true, "color": "blue"}},
          {"id": "eu-ramp", "type": "rollout", "condition": {"country": {"$in": ["FR", "DE"]}},
           "coverage": 0.2, "value": {"enabled": true}, "environments": ["prod"]},
          {"id": "color-test", "type": "experiment", "key": "checkout-color", "coverage": 0.5,
           "variations": [
             {"key": "red", "weight": 0.5, "value": {"enabled": true, "color": "red"}},
             {"key": "blue", "weight": 0.5, "value": {"enabled": true, "color": "blue"}}
           ]}
        ]
      }
    }
  },
  "values": {"new_checkout": {"enabled": false, "color": "red"}}
}
```

## AppConfig fields

| Field | Description |
|-------|-------------|
| `version` | Always `"1"`. |
| `flags.<key>` | Flag definition. Keys: letters, digits, `_`, `-` (max 64), starting with a letter or `_`. |
| `flags.<key>.attributes` | Typed attributes with AppConfig constraints: `type` (`string`, `number`, `boolean`, `string[]`, `number[]`), `enum`, `pattern`, `minimum`, `maximum`, `required`, `elements`. |
| `flags.<key>._deprecation` | `{"status": "planned"}` marks a flag for removal. |
| `values.<key>` | The default value: `enabled` (required) plus attribute values. |

Validation runs on every new version (and on `ValidateConfiguration`): invalid documents are rejected with
`BadRequestException` (`Reason: InvalidConfiguration`) listing every problem.

## OpenFlags extensions (`_openflags`)

### Per-environment values

`defaults` overrides the default value per environment (by name or ID); keys are merged over `values`.
The UI's per-environment toggles edit this block.

### Rules

Rules are evaluated in order; the first matching rule wins, otherwise the environment value is served.

| Field | Applies to | Description |
|-------|------------|-------------|
| `id` | all | Rule identifier (reported in evaluation results). |
| `type` | all | `force`, `rollout` or `experiment`. |
| `condition` | all | Targeting condition (below). Empty matches everyone. |
| `environments` | all | Restrict the rule to these environments (names or IDs). |
| `disabled` | all | Keep the rule but skip it. |
| `value` | force, rollout | Merged over the default value and served when the rule matches. |
| `coverage` | rollout (required), experiment | Fraction (0-1) of matching users included. |
| `hashAttribute` | rollout, experiment | Attribute identifying a user (default `id`). |
| `seed` | rollout, experiment | Hash seed (default: the flag key / experiment key). |
| `key` | experiment | Experiment key (default: the flag key), reported to exposure callbacks. |
| `variations` | experiment | At least two `{key, name, weight, value}`; weights must sum to 1. |

Rollouts and experiments hash `seed + hashAttribute value` with the GrowthBook v2 algorithm, so a user
always gets the same result and increasing a rollout's coverage only adds users. Users without the hash
attribute never match rollouts or experiments.

### Conditions

Conditions use the GrowthBook / MongoDB query syntax on user attributes. Dotted paths reach nested
attributes (`"user.plan"`, `"tags.0"`).

| Operator | Example |
|----------|---------|
| equality | `{"plan": "beta"}` |
| `$eq`, `$ne` | `{"plan": {"$ne": "free"}}` |
| `$in`, `$nin` (and case-insensitive `$ini`, `$nini`) | `{"country": {"$in": ["FR", "DE"]}}` |
| `$gt`, `$gte`, `$lt`, `$lte` | `{"age": {"$gte": 18}}` |
| `$regex`, `$regexi` | `{"email": {"$regex": "@corp\\.com$"}}` |
| `$exists` | `{"betaOptIn": {"$exists": true}}` |
| `$vgt`, `$vgte`, `$vlt`, `$vlte`, `$veq`, `$vne` (semantic versions) | `{"appVersion": {"$vgte": "2.4.0"}}` |
| `$elemMatch`, `$all`, `$size` (arrays) | `{"roles": {"$elemMatch": {"$eq": "admin"}}}` |
| `$type` | `{"id": {"$type": "string"}}` |
| `$and`, `$or`, `$nor`, `$not` | `{"$or": [{"plan": "beta"}, {"staff": true}]}` |

Regexes use Go's RE2 syntax (no lookarounds or backreferences). The UI condition builder covers the
common operators; switch to its JSON field for anything else.

## Evaluating

```bash
curl -X POST http://localhost:9340/openflags/v1/evaluate  # SigV4-signed
{"application": "shop", "environment": "prod", "profile": "flags",
 "attributes": {"id": "user-42", "country": "FR", "email": "a@corp.com"}}
```

```json
{
  "configurationVersion": 7,
  "flags": {
    "new_checkout": {"key": "new_checkout", "enabled": true, "value": {"enabled": true, "color": "blue"},
                     "source": "force", "ruleId": "staff"}
  }
}
```

`source` is `defaultValue`, `force` (targeting or rollout rule), `experiment` (with an `experiment`
block: key, variation key and index), or `unknownFeature`. Add `"useLatest": true` to evaluate the latest
version before deploying it (the UI test panel does this).
