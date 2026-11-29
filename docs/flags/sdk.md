# SDKs

Three ways to read flags from an application:

| Option | Targeting | Credentials | Best for |
|--------|-----------|-------------|----------|
| AWS SDK / AppConfig agent (`appconfigdata`) | No (environment values) | AWS access key | Existing AppConfig integrations, simple on/off flags |
| Local evaluation: Go SDK or a GrowthBook SDK | Yes, in-process | SDK key | Backends and frontends evaluating many flags per request |
| Remote evaluation: `POST /openflags/v1/sdk/{key}/evaluate` | Yes, on the server | SDK key | Clients that must not see the targeting rules |

## SDK keys

An SDK key grants read access to the **deployed** flags of one profile in one environment. Create one in
the web UI (application → **SDK keys**) or with `POST /openflags/v1/applications/{app}/sdkkeys`. The key
(`sdk-...`) is shown once; OpenFlags stores only its SHA-256 hash. Revoke keys you no longer use.

SDK keys expose your targeting rules (condition values) to whoever holds them. For browser apps where
that matters, use remote evaluation.

## Go SDK

```go
import "github.com/tguidoux/openaws/pkgs/v1/flags/client"

c, err := client.New(ctx, client.Options{
    Endpoint: "http://localhost:9370",
    SDKKey:   os.Getenv("OPENFLAGS_SDK_KEY"),
    // RefreshInterval: 30 * time.Second (default), uses ETags
    OnExperimentViewed: func(experiment, variation string, attrs client.Attributes) {
        analytics.Track("experiment_viewed", attrs["id"], experiment, variation)
    },
})
if err != nil { ... }
defer c.Close()

user := client.Attributes{"id": "user-42", "country": "FR", "plan": "beta"}
if c.IsOn("new_checkout", user) { ... }
color := c.String("new_checkout", "color", user, "red")
r := c.Evaluate("new_checkout", user) // Enabled, Value, Source, RuleID, VariationKey
```

Evaluation uses the same engine as the server (`pkgs/v1/flags/eval`), so results match the evaluation API
and the UI test panel. A runnable example lives in
[apps/go/flags/playground/sdk_example](../../apps/go/flags/playground/sdk_example/main.go).

## GrowthBook SDKs

`/api/features/{sdkKey}` serves the GrowthBook SDK payload format, so GrowthBook client libraries can use
OpenFlags as their API host:

```js
import { GrowthBook } from "@growthbook/growthbook";

const gb = new GrowthBook({
  apiHost: "http://localhost:9370",
  clientKey: "sdk-XXXX",
  attributes: { id: "user-42", country: "FR" },
  trackingCallback: (experiment, result) => analytics.track("experiment_viewed", experiment.key, result.key),
});
await gb.init();
if (gb.isOn("new_checkout")) { ... }
const flag = gb.getFeatureValue("new_checkout", false); // true, false, or {enabled, ...attributes}
```

In this format a flag without attributes is `true`/`false`, and a flag with attributes is its value object
when enabled and `false` when disabled, so `isOn` works for every flag. Use `?format=appconfig` (the Go
SDK does) to always get `{"enabled": ..., ...}` objects. Streaming (SSE), encrypted payloads, sticky
bucketing and visual editor experiments are not supported.

## AWS SDKs

```go
cfg, _ := config.LoadDefaultConfig(ctx, config.WithBaseEndpoint("http://localhost:9370"))
data := appconfigdata.NewFromConfig(cfg)
s, _ := data.StartConfigurationSession(ctx, &appconfigdata.StartConfigurationSessionInput{
    ApplicationIdentifier: aws.String("demo"), EnvironmentIdentifier: aws.String("prod"),
    ConfigurationProfileIdentifier: aws.String("flags"),
})
out, _ := data.GetLatestConfiguration(ctx, &appconfigdata.GetLatestConfigurationInput{ConfigurationToken: s.InitialConfigurationToken})
// out.Configuration: {"new_checkout":{"enabled":false}, ...}; poll again with out.NextPollConfigurationToken
```
