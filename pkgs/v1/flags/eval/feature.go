package eval

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
)

// Feature is the client-side definition of one flag: a default value and
// ordered rules. It is the GrowthBook SDK "FeatureDefinition" format, so the
// payload OpenFlags serves can be consumed by GrowthBook client SDKs too.
type Feature struct {
	DefaultValue any    `json:"defaultValue"`
	Rules        []Rule `json:"rules,omitempty"`
}

// ParentCondition is a prerequisite: the parent flag's evaluated value
// (exposed as the "value" attribute) must match Condition. When Gate is set
// and the prerequisite fails, the whole flag evaluates to null.
type ParentCondition struct {
	ID        string    `json:"id"`
	Condition Condition `json:"condition"`
	Gate      bool      `json:"gate,omitempty"`
}

// Filter restricts a rule to users whose hash (seeded by Seed) falls in one
// of Ranges; used for mutually exclusive experiments.
type Filter struct {
	Attribute   string  `json:"attribute,omitempty"`
	Seed        string  `json:"seed"`
	HashVersion int     `json:"hashVersion,omitempty"`
	Ranges      []Range `json:"ranges"`
}

// Namespace is the legacy [name, start, end] mutual-exclusion namespace.
type Namespace struct {
	Name  string
	Start float64
	End   float64
}

// MarshalJSON encodes the namespace as a [name, start, end] array.
func (n Namespace) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{n.Name, n.Start, n.End})
}

// UnmarshalJSON decodes a [name, start, end] array.
func (n *Namespace) UnmarshalJSON(data []byte) error {
	var raw []any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw) != 3 {
		return fmt.Errorf("namespace must be [name, start, end]")
	}
	name, ok1 := raw[0].(string)
	start, ok2 := raw[1].(float64)
	end, ok3 := raw[2].(float64)
	if !ok1 || !ok2 || !ok3 {
		return fmt.Errorf("namespace must be [string, number, number]")
	}
	*n = Namespace{Name: name, Start: start, End: end}
	return nil
}

// VariationMeta names an experiment variation.
type VariationMeta struct {
	Key         string `json:"key,omitempty"`
	Name        string `json:"name,omitempty"`
	Passthrough bool   `json:"passthrough,omitempty"`
}

// Rule is one feature rule. A rule with Force set is a targeting rule (when
// Coverage or Range is set it is a percentage rollout); a rule with
// Variations is an experiment.
type Rule struct {
	ID                string            `json:"id,omitempty"`
	Condition         Condition         `json:"condition,omitempty"`
	ParentConditions  []ParentCondition `json:"parentConditions,omitempty"`
	Force             any               `json:"force,omitempty"`
	HasForce          bool              `json:"-"`
	Coverage          *float64          `json:"coverage,omitempty"`
	Range             *Range            `json:"range,omitempty"`
	HashAttribute     string            `json:"hashAttribute,omitempty"`
	FallbackAttribute string            `json:"fallbackAttribute,omitempty"`
	Seed              string            `json:"seed,omitempty"`
	HashVersion       int               `json:"hashVersion,omitempty"`
	Variations        []any             `json:"variations,omitempty"`
	Weights           []float64         `json:"weights,omitempty"`
	Key               string            `json:"key,omitempty"`
	Namespace         *Namespace        `json:"namespace,omitempty"`
	Filters           []Filter          `json:"filters,omitempty"`
	Ranges            []Range           `json:"ranges,omitempty"`
	Meta              []VariationMeta   `json:"meta,omitempty"`
	Name              string            `json:"name,omitempty"`
	Phase             string            `json:"phase,omitempty"`
}

type ruleAlias Rule

// UnmarshalJSON records whether "force" is present, since null and false
// are valid forced values.
func (r *Rule) UnmarshalJSON(data []byte) error {
	var a ruleAlias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	_, a.HasForce = keys["force"]
	*r = Rule(a)
	return nil
}

// MarshalJSON writes "force" whenever HasForce is set, even for null/false.
func (r Rule) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(ruleAlias(r))
	if err != nil || !r.HasForce {
		return data, err
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	m["force"] = r.Force
	return json.Marshal(m)
}

// Experiment is an A/B test: users are hashed into one of Variations.
type Experiment struct {
	Key              string            `json:"key"`
	Variations       []any             `json:"variations"`
	Weights          []float64         `json:"weights,omitempty"`
	Coverage         *float64          `json:"coverage,omitempty"`
	HashAttribute    string            `json:"hashAttribute,omitempty"`
	Seed             string            `json:"seed,omitempty"`
	HashVersion      int               `json:"hashVersion,omitempty"`
	Condition        Condition         `json:"condition,omitempty"`
	ParentConditions []ParentCondition `json:"parentConditions,omitempty"`
	Namespace        *Namespace        `json:"namespace,omitempty"`
	Filters          []Filter          `json:"filters,omitempty"`
	Ranges           []Range           `json:"ranges,omitempty"`
	Meta             []VariationMeta   `json:"meta,omitempty"`
	Active           *bool             `json:"active,omitempty"`
	Force            *int              `json:"force,omitempty"`
	Name             string            `json:"name,omitempty"`
	Phase            string            `json:"phase,omitempty"`
}

// ExperimentResult is the outcome of running an experiment for one user.
type ExperimentResult struct {
	Key              string   `json:"key"`
	FeatureID        *string  `json:"featureId"`
	InExperiment     bool     `json:"inExperiment"`
	HashUsed         bool     `json:"hashUsed"`
	VariationID      int      `json:"variationId"`
	Value            any      `json:"value"`
	HashAttribute    string   `json:"hashAttribute"`
	HashValue        any      `json:"hashValue"`
	Bucket           *float64 `json:"bucket,omitempty"`
	Name             string   `json:"name,omitempty"`
	Passthrough      bool     `json:"passthrough,omitempty"`
	StickyBucketUsed bool     `json:"stickyBucketUsed"`
}

// Source explains why a flag evaluated to its value.
type Source string

// Feature result sources (GrowthBook-compatible).
const (
	SourceUnknownFeature     Source = "unknownFeature"
	SourceDefaultValue       Source = "defaultValue"
	SourceForce              Source = "force"
	SourceOverride           Source = "override"
	SourceExperiment         Source = "experiment"
	SourcePrerequisite       Source = "prerequisite"
	SourceCyclicPrerequisite Source = "cyclicPrerequisite"
)

// FeatureResult is the evaluated value of one flag for one user.
type FeatureResult struct {
	Value            any               `json:"value"`
	On               bool              `json:"on"`
	Off              bool              `json:"off"`
	Source           Source            `json:"source"`
	RuleID           string            `json:"ruleId"`
	Experiment       *Experiment       `json:"experiment,omitempty"`
	ExperimentResult *ExperimentResult `json:"experimentResult,omitempty"`
}

// Context is everything needed to evaluate flags for one user.
type Context struct {
	// Attributes describe the user/request (id, country, plan, version, ...).
	Attributes Attributes
	// Features are the flag definitions, keyed by flag key.
	Features map[string]Feature
	// SavedGroups are referenced by $inGroup / $notInGroup / $savedGroup.
	SavedGroups SavedGroups
	// ForcedVariations pins experiment keys to a variation index (QA).
	ForcedVariations map[string]int
	// ForcedFeatures overrides flag values (QA, tests).
	ForcedFeatures map[string]any
	// QAMode disables random assignment: users get the control variation.
	QAMode bool
	// Disabled turns every experiment off (users get the control variation).
	Disabled bool
	// OnExperimentViewed is called each time a user is bucketed into an
	// experiment, to forward exposures to an analytics pipeline.
	OnExperimentViewed func(exp *Experiment, res *ExperimentResult)
}

// EvalFeature evaluates the flag key for the context's user.
func (c *Context) EvalFeature(key string) FeatureResult {
	return c.evalFeature(key, map[string]bool{})
}

// EvalAll evaluates every flag of the context.
func (c *Context) EvalAll() map[string]FeatureResult {
	out := make(map[string]FeatureResult, len(c.Features))
	for key := range c.Features {
		out[key] = c.EvalFeature(key)
	}
	return out
}

// IsOn reports whether the flag evaluates to a truthy value.
func (c *Context) IsOn(key string) bool { return c.EvalFeature(key).On }

func featureResult(value any, source Source, ruleID string, exp *Experiment, res *ExperimentResult) FeatureResult {
	return FeatureResult{
		Value: value, On: truthy(value), Off: !truthy(value),
		Source: source, RuleID: ruleID,
		Experiment: exp, ExperimentResult: res,
	}
}

func (c *Context) evalFeature(key string, stack map[string]bool) FeatureResult {
	if stack[key] {
		return featureResult(nil, SourceCyclicPrerequisite, "", nil, nil)
	}
	stack[key] = true

	if v, ok := c.ForcedFeatures[key]; ok {
		return featureResult(v, SourceOverride, "", nil, nil)
	}
	feature, ok := c.Features[key]
	if !ok {
		return featureResult(nil, SourceUnknownFeature, "", nil, nil)
	}

rules:
	for i := range feature.Rules {
		rule := &feature.Rules[i]
		for _, pc := range rule.ParentConditions {
			passed, cyclic := c.prerequisitePasses(pc, stack)
			if cyclic {
				return featureResult(nil, SourceCyclicPrerequisite, "", nil, nil)
			}
			if !passed {
				if pc.Gate {
					return featureResult(nil, SourcePrerequisite, "", nil, nil)
				}
				continue rules
			}
		}
		if len(rule.Filters) > 0 && c.isFilteredOut(rule.Filters) {
			continue
		}
		if rule.HasForce {
			if rule.Condition != nil && !c.conditionPasses(rule.Condition) {
				continue
			}
			seed := rule.Seed
			if seed == "" {
				seed = key
			}
			if !c.isIncludedInRollout(seed, rule.HashAttribute, rule.Range, rule.Coverage, rule.HashVersion) {
				continue
			}
			return featureResult(rule.Force, SourceForce, rule.ID, nil, nil)
		}
		if len(rule.Variations) == 0 {
			continue
		}
		exp := experimentFromRule(key, rule)
		res := c.runExperiment(exp, &key, stack)
		if res.InExperiment && !res.Passthrough {
			return featureResult(res.Value, SourceExperiment, rule.ID, exp, res)
		}
	}
	return featureResult(feature.DefaultValue, SourceDefaultValue, "", nil, nil)
}

func experimentFromRule(featureKey string, rule *Rule) *Experiment {
	key := rule.Key
	if key == "" {
		key = featureKey
	}
	return &Experiment{
		Key: key, Variations: rule.Variations, Weights: rule.Weights,
		Coverage: rule.Coverage, HashAttribute: rule.HashAttribute,
		Seed: rule.Seed, HashVersion: rule.HashVersion,
		Condition: rule.Condition, Namespace: rule.Namespace,
		Filters: rule.Filters, Ranges: rule.Ranges, Meta: rule.Meta,
		Name: rule.Name, Phase: rule.Phase,
	}
}

// prerequisitePasses evaluates a parent flag on a copy of the stack so
// sibling prerequisites don't see each other.
func (c *Context) prerequisitePasses(pc ParentCondition, stack map[string]bool) (passed, cyclic bool) {
	copied := make(map[string]bool, len(stack))
	for k, v := range stack {
		copied[k] = v
	}
	parent := c.evalFeature(pc.ID, copied)
	if parent.Source == SourceCyclicPrerequisite {
		return false, true
	}
	cond := pc.Condition
	if cond == nil {
		cond = Condition{}
	}
	return EvalCondition(Attributes{"value": parent.Value}, cond, c.SavedGroups), false
}

func (c *Context) conditionPasses(cond Condition) bool {
	return EvalCondition(c.Attributes, cond, c.SavedGroups)
}

// RunExperiment runs a standalone experiment (not attached to a flag).
func (c *Context) RunExperiment(exp *Experiment) *ExperimentResult {
	return c.runExperiment(exp, nil, map[string]bool{})
}

func (c *Context) runExperiment(exp *Experiment, featureID *string, stack map[string]bool) *ExperimentResult {
	notIn := func() *ExperimentResult { return c.experimentResult(exp, -1, false, featureID, nil) }
	if len(exp.Variations) < 2 || c.Disabled {
		return notIn()
	}
	if v, ok := c.ForcedVariations[exp.Key]; ok {
		return c.experimentResult(exp, v, false, featureID, nil)
	}
	if exp.Active != nil && !*exp.Active {
		return notIn()
	}
	_, hashValue := c.hashAttribute(exp.HashAttribute)
	if hashValue == nil {
		return notIn()
	}
	if len(exp.Filters) > 0 {
		if c.isFilteredOut(exp.Filters) {
			return notIn()
		}
	} else if exp.Namespace != nil && !InNamespace(hashString(hashValue), *exp.Namespace) {
		return notIn()
	}
	if exp.Condition != nil && !c.conditionPasses(exp.Condition) {
		return notIn()
	}
	for _, pc := range exp.ParentConditions {
		if passed, _ := c.prerequisitePasses(pc, stack); !passed {
			return notIn()
		}
	}
	seed := exp.Seed
	if seed == "" {
		seed = exp.Key
	}
	n, ok := Hash(seed, hashString(hashValue), hashVersionOr1(exp.HashVersion))
	if !ok {
		return notIn()
	}
	ranges := exp.Ranges
	if ranges == nil {
		coverage := 1.0
		if exp.Coverage != nil {
			coverage = *exp.Coverage
		}
		ranges = BucketRanges(len(exp.Variations), coverage, exp.Weights)
	}
	assigned := ChooseVariation(n, ranges)
	if assigned < 0 {
		return notIn()
	}
	if exp.Force != nil {
		return c.experimentResult(exp, *exp.Force, false, featureID, nil)
	}
	if c.QAMode {
		return notIn()
	}
	res := c.experimentResult(exp, assigned, true, featureID, &n)
	if c.OnExperimentViewed != nil {
		c.OnExperimentViewed(exp, res)
	}
	return res
}

func (c *Context) experimentResult(exp *Experiment, variation int, hashUsed bool, featureID *string, bucket *float64) *ExperimentResult {
	inExperiment := true
	if variation < 0 || variation >= len(exp.Variations) {
		variation = 0
		inExperiment = false
	}
	attr, hashValue := c.hashAttribute(exp.HashAttribute)
	if hashValue == nil {
		hashValue = ""
	}
	var meta VariationMeta
	if variation < len(exp.Meta) {
		meta = exp.Meta[variation]
	}
	key := meta.Key
	if key == "" {
		key = strconv.Itoa(variation)
	}
	var value any
	if variation < len(exp.Variations) {
		value = exp.Variations[variation]
	}
	return &ExperimentResult{
		Key: key, FeatureID: featureID, InExperiment: inExperiment, HashUsed: hashUsed,
		VariationID: variation, Value: value, HashAttribute: attr, HashValue: hashValue,
		Bucket: bucket, Name: meta.Name, Passthrough: meta.Passthrough,
	}
}

// hashAttribute returns the attribute used for hashing (default "id") and
// its value, or nil when it is missing or not hashable (only non-empty
// strings and non-zero numbers identify a user).
func (c *Context) hashAttribute(attr string) (string, any) {
	if attr == "" {
		attr = "id"
	}
	v := c.Attributes[attr]
	switch t := v.(type) {
	case string:
		if t != "" {
			return attr, t
		}
	default:
		if f, ok := toFloat(v); ok && f != 0 && !math.IsInf(f, 0) && !math.IsNaN(f) {
			return attr, v
		}
	}
	return attr, nil
}

func (c *Context) isFilteredOut(filters []Filter) bool {
	for _, f := range filters {
		_, hv := c.hashAttribute(f.Attribute)
		if hv == nil {
			return true
		}
		version := f.HashVersion
		if version == 0 {
			version = 2
		}
		n, ok := Hash(f.Seed, hashString(hv), version)
		if !ok {
			return true
		}
		in := false
		for _, r := range f.Ranges {
			if InRange(n, r) {
				in = true
				break
			}
		}
		if !in {
			return true
		}
	}
	return false
}

func (c *Context) isIncludedInRollout(seed, hashAttr string, rng *Range, coverage *float64, hashVersion int) bool {
	if rng == nil && coverage == nil {
		return true
	}
	if rng == nil && *coverage == 0 {
		return false
	}
	_, hv := c.hashAttribute(hashAttr)
	if hv == nil {
		return false
	}
	n, ok := Hash(seed, hashString(hv), hashVersionOr1(hashVersion))
	if !ok {
		return false
	}
	if rng != nil {
		return InRange(n, *rng)
	}
	return n < *coverage
}

func hashVersionOr1(v int) int {
	if v == 0 {
		return 1
	}
	return v
}

func hashString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if f, ok := toFloat(v); ok {
		return formatJSNumber(f)
	}
	return fmt.Sprint(v)
}

// formatJSNumber formats a float like JavaScript's String(n) for the common
// cases (integers print without a decimal point).
func formatJSNumber(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}
