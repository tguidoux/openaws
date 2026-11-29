package main

// Command sdk_example shows the OpenFlags Go SDK (pkgs/v1/flags/client):
// it downloads the flags of one environment with an SDK key and evaluates
// them locally for a few users (targeting rules, rollouts, experiments).
//
// Run a server, create an SDK key in the web UI (Applications → SDK keys),
// then:
//
//	bazel run //apps/go/flags/playground/sdk_example -- \
//	  -endpoint http://localhost:9340 -key sdk-... -flag new_checkout
import (
	"context"
	"flag"
	"fmt"
	"log"

	"github.com/tguidoux/openaws/pkgs/v1/flags/client"
)

func main() {
	endpoint := flag.String("endpoint", "http://localhost:9340", "OpenFlags API endpoint")
	key := flag.String("key", "", "SDK key (sdk-...)")
	flagKey := flag.String("flag", "new_checkout", "flag to evaluate")
	flag.Parse()
	if *key == "" {
		log.Fatal("-key is required: create an SDK key in the OpenFlags web UI")
	}

	c, err := client.New(context.Background(), client.Options{
		Endpoint: *endpoint,
		SDKKey:   *key,
		OnExperimentViewed: func(experiment, variation string, attrs client.Attributes) {
			fmt.Printf("  exposure: %v saw %s/%s\n", attrs["id"], experiment, variation)
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()

	fmt.Printf("loaded configuration version %d with flags %v\n", c.Version(), c.Keys())
	users := []client.Attributes{
		{"id": "user-1", "plan": "beta", "country": "FR"},
		{"id": "user-2", "plan": "free", "country": "US"},
		{"id": "user-3", "plan": "free", "country": "DE", "appVersion": "2.4.0"},
	}
	for _, u := range users {
		r := c.Evaluate(*flagKey, u)
		fmt.Printf("%s: enabled=%v value=%v source=%s rule=%q variation=%q\n",
			u["id"], r.Enabled, r.Value, r.Source, r.RuleID, r.VariationKey)
	}
}
