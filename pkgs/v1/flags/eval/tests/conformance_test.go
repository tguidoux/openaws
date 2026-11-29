package tests

import (
	"encoding/json"
	"math"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/flags/eval"
)

// suite is the subset of the GrowthBook SDK spec suite used by OpenFlags.
type suite struct {
	EvalCondition   [][]json.RawMessage `json:"evalCondition"`
	Hash            [][]json.RawMessage `json:"hash"`
	GetBucketRange  [][]json.RawMessage `json:"getBucketRange"`
	Feature         [][]json.RawMessage `json:"feature"`
	Run             [][]json.RawMessage `json:"run"`
	ChooseVariation [][]json.RawMessage `json:"chooseVariation"`
	InNamespace     [][]json.RawMessage `json:"inNamespace"`
	GetEqualWeights [][]json.RawMessage `json:"getEqualWeights"`
}

// gbContext is the "context" object of feature/run cases.
type gbContext struct {
	Attributes       map[string]any          `json:"attributes"`
	Features         map[string]eval.Feature `json:"features"`
	SavedGroups      map[string]any          `json:"savedGroups"`
	ForcedVariations map[string]int          `json:"forcedVariations"`
	QAMode           bool                    `json:"qaMode"`
	Enabled          *bool                   `json:"enabled"`
	URL              string                  `json:"url"`
}

func (g gbContext) toContext() *eval.Context {
	attrs := g.Attributes
	if attrs == nil {
		attrs = map[string]any{}
	}
	return &eval.Context{
		Attributes: attrs, Features: g.Features, SavedGroups: g.SavedGroups,
		ForcedVariations: g.ForcedVariations, QAMode: g.QAMode,
		Disabled: g.Enabled != nil && !*g.Enabled,
	}
}

func loadSuite(t *testing.T) suite {
	t.Helper()
	data, err := os.ReadFile("testdata/cases.json")
	require.NoError(t, err)
	var s suite
	require.NoError(t, json.Unmarshal(data, &s))
	return s
}

func decode(t *testing.T, raw json.RawMessage, out any) {
	t.Helper()
	require.NoError(t, json.Unmarshal(raw, out))
}

func TestConformance_EvalCondition(t *testing.T) {
	for _, c := range loadSuite(t).EvalCondition {
		var name string
		var cond, attrs map[string]any
		var want bool
		decode(t, c[0], &name)
		decode(t, c[1], &cond)
		decode(t, c[2], &attrs)
		decode(t, c[3], &want)
		var groups map[string]any
		if len(c) > 4 {
			decode(t, c[4], &groups)
		}
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, want, eval.EvalCondition(attrs, cond, groups))
		})
	}
}

func TestConformance_Hash(t *testing.T) {
	for _, c := range loadSuite(t).Hash {
		var seed, value string
		var version int
		var want *float64
		decode(t, c[0], &seed)
		decode(t, c[1], &value)
		decode(t, c[2], &version)
		decode(t, c[3], &want)
		n, ok := eval.Hash(seed, value, version)
		if want == nil {
			assert.False(t, ok, "%s/%s v%d", seed, value, version)
			continue
		}
		assert.True(t, ok)
		assert.InDelta(t, *want, n, 1e-9, "%s/%s v%d", seed, value, version)
	}
}

func TestConformance_BucketRanges(t *testing.T) {
	for _, c := range loadSuite(t).GetBucketRange {
		var name string
		var args []json.RawMessage
		var want [][2]float64
		decode(t, c[0], &name)
		decode(t, c[1], &args)
		decode(t, c[2], &want)
		var n int
		var coverage float64
		var weights []float64
		decode(t, args[0], &n)
		decode(t, args[1], &coverage)
		decode(t, args[2], &weights)
		t.Run(name, func(t *testing.T) {
			got := eval.BucketRanges(n, coverage, weights)
			require.Len(t, got, len(want))
			for i := range want {
				assert.InDelta(t, want[i][0], got[i][0], 1e-6)
				assert.InDelta(t, want[i][1], got[i][1], 1e-6)
			}
		})
	}
}

func TestConformance_ChooseVariation(t *testing.T) {
	for _, c := range loadSuite(t).ChooseVariation {
		var name string
		var n float64
		var ranges []eval.Range
		var want int
		decode(t, c[0], &name)
		decode(t, c[1], &n)
		decode(t, c[2], &ranges)
		decode(t, c[3], &want)
		assert.Equal(t, want, eval.ChooseVariation(n, ranges), name)
	}
}

func TestConformance_InNamespace(t *testing.T) {
	for _, c := range loadSuite(t).InNamespace {
		var name, id string
		var ns eval.Namespace
		var want bool
		decode(t, c[0], &name)
		decode(t, c[1], &id)
		decode(t, c[2], &ns)
		decode(t, c[3], &want)
		assert.Equal(t, want, eval.InNamespace(id, ns), name)
	}
}

func TestConformance_EqualWeights(t *testing.T) {
	for _, c := range loadSuite(t).GetEqualWeights {
		var n int
		var want []float64
		decode(t, c[0], &n)
		decode(t, c[1], &want)
		got := eval.EqualWeights(n)
		require.Len(t, got, len(want))
		for i := range want {
			assert.InDelta(t, want[i], got[i], 1e-6)
		}
	}
}

// featureCaseUnsupported lists GrowthBook features OpenFlags does not
// implement (sticky bucketing, contextual bandits, URL targeting).
func featureCaseUnsupported(raw json.RawMessage) bool {
	var probe map[string]any
	_ = json.Unmarshal(raw, &probe)
	if _, ok := probe["contextualBandits"]; ok {
		return true
	}
	if _, ok := probe["url"]; ok {
		return true
	}
	return false
}

func TestConformance_Feature(t *testing.T) {
	for _, c := range loadSuite(t).Feature {
		var name, key string
		decode(t, c[0], &name)
		decode(t, c[2], &key)
		if featureCaseUnsupported(c[1]) {
			continue
		}
		t.Run(name, func(t *testing.T) {
			var g gbContext
			decode(t, c[1], &g)
			var want map[string]any
			decode(t, c[3], &want)
			got := g.toContext().EvalFeature(key)
			gotJSON, err := json.Marshal(got)
			require.NoError(t, err)
			var gotMap map[string]any
			require.NoError(t, json.Unmarshal(gotJSON, &gotMap))
			assert.Equal(t, want["value"], gotMap["value"], "value")
			assert.Equal(t, want["source"], gotMap["source"], "source")
			assert.Equal(t, want["on"], gotMap["on"], "on")
			if wantRes, ok := want["experimentResult"].(map[string]any); ok {
				gotRes, _ := gotMap["experimentResult"].(map[string]any)
				require.NotNil(t, gotRes, "experimentResult")
				for _, k := range []string{"value", "variationId", "inExperiment", "hashUsed", "hashAttribute", "hashValue", "key"} {
					assert.Equal(t, wantRes[k], gotRes[k], "experimentResult.%s", k)
				}
				if b, ok := wantRes["bucket"].(float64); ok {
					assert.InDelta(t, b, gotRes["bucket"], 1e-9)
				}
			}
		})
	}
}

func TestConformance_Run(t *testing.T) {
	for _, c := range loadSuite(t).Run {
		var name string
		decode(t, c[0], &name)
		if featureCaseUnsupported(c[1]) {
			continue
		}
		t.Run(name, func(t *testing.T) {
			var g gbContext
			var exp eval.Experiment
			var want any
			var inExp, hashUsed bool
			decode(t, c[1], &g)
			decode(t, c[2], &exp)
			decode(t, c[3], &want)
			decode(t, c[4], &inExp)
			decode(t, c[5], &hashUsed)
			res := g.toContext().RunExperiment(&exp)
			assert.Equal(t, normalise(want), normalise(res.Value), "value")
			assert.Equal(t, inExp, res.InExperiment, "inExperiment")
			assert.Equal(t, hashUsed, res.HashUsed, "hashUsed")
		})
	}
}

func normalise(v any) any {
	data, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(data, &out)
	if f, ok := out.(float64); ok && f == math.Trunc(f) {
		return f
	}
	return out
}
