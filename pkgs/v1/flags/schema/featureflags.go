// Package schema handles the AWS AppConfig feature-flag document format
// (configuration profiles of type AWS.AppConfig.FeatureFlags) and the
// OpenFlags extensions stored inside it: targeting rules, percentage
// rollouts, experiments and per-environment defaults.
//
// A document looks like:
//
//	{
//	  "version": "1",
//	  "flags": {
//	    "new_checkout": {
//	      "name": "New checkout",
//	      "attributes": {"color": {"constraints": {"type": "string", "enum": ["red", "blue"]}}},
//	      "_openflags": {
//	        "defaults": {"prod": {"enabled": false}},
//	        "rules": [
//	          {"id": "beta", "type": "force", "condition": {"plan": "beta"}, "value": {"enabled": true}},
//	          {"id": "ramp", "type": "rollout", "coverage": 0.2, "value": {"enabled": true}},
//	          {"id": "color-test", "type": "experiment", "variations": [
//	            {"key": "red", "weight": 0.5, "value": {"color": "red"}},
//	            {"key": "blue", "weight": 0.5, "value": {"color": "blue"}}]}
//	        ]
//	      }
//	    }
//	  },
//	  "values": {"new_checkout": {"enabled": true, "color": "red"}}
//	}
//
// "flags" and "values" are the AppConfig format; "_openflags" is ignored by
// AppConfig clients, so documents stay portable. The static (context-free)
// view served by AppConfigData is the values map; targeting is applied by
// the OpenFlags evaluation API and SDKs, which consume the compiled
// GrowthBook-style features produced by Compile.
package schema

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/flags/eval"
)

// ProfileTypeFeatureFlags is the AppConfig configuration profile type for
// feature flags.
const ProfileTypeFeatureFlags = "AWS.AppConfig.FeatureFlags"

// ProfileTypeFreeform is the AppConfig configuration profile type for
// arbitrary configuration data.
const ProfileTypeFreeform = "AWS.Freeform"

// Rule types.
const (
	RuleForce      = "force"
	RuleRollout    = "rollout"
	RuleExperiment = "experiment"
)

// Document is an AppConfig feature-flag document.
type Document struct {
	Version string                    `json:"version"`
	Flags   map[string]FlagDefinition `json:"flags"`
	Values  map[string]FlagValue      `json:"values"`
}

// FlagValue is the value of one flag: "enabled" plus attribute values.
type FlagValue = map[string]any

// FlagDefinition describes one flag.
type FlagDefinition struct {
	Name        string               `json:"name,omitempty"`
	Description string               `json:"description,omitempty"`
	Attributes  map[string]Attribute `json:"attributes,omitempty"`
	// Deprecation is AppConfig's "_deprecation": {"status": "planned"}.
	Deprecation map[string]any `json:"_deprecation,omitempty"`
	CreatedAt   string         `json:"_createdAt,omitempty"`
	UpdatedAt   string         `json:"_updatedAt,omitempty"`
	// OpenFlags holds the targeting extensions (ignored by AppConfig).
	OpenFlags *Targeting `json:"_openflags,omitempty"`
}

// Attribute is a typed flag attribute.
type Attribute struct {
	Description string      `json:"description,omitempty"`
	Constraints Constraints `json:"constraints"`
}

// Constraints restrict an attribute value (AppConfig format).
type Constraints struct {
	Type     string       `json:"type"`
	Required bool         `json:"required,omitempty"`
	Enum     []any        `json:"enum,omitempty"`
	Pattern  string       `json:"pattern,omitempty"`
	Minimum  *float64     `json:"minimum,omitempty"`
	Maximum  *float64     `json:"maximum,omitempty"`
	Elements *Constraints `json:"elements,omitempty"`
}

// Targeting is the OpenFlags extension block of a flag.
type Targeting struct {
	// Defaults override the flag value per environment (keyed by
	// environment name or ID), e.g. {"prod": {"enabled": false}}.
	Defaults map[string]FlagValue `json:"defaults,omitempty"`
	// Rules are evaluated in order; the first matching rule wins.
	Rules []Rule `json:"rules,omitempty"`
}

// Rule is one targeting rule.
type Rule struct {
	ID          string `json:"id,omitempty"`
	Description string `json:"description,omitempty"`
	// Type is force, rollout or experiment.
	Type string `json:"type"`
	// Disabled rules are kept but skipped.
	Disabled bool `json:"disabled,omitempty"`
	// Environments restricts the rule to these environment names or IDs
	// (empty = every environment).
	Environments []string `json:"environments,omitempty"`
	// Condition is a GrowthBook/MongoDB-style targeting condition.
	Condition eval.Condition `json:"condition,omitempty"`
	// Value is merged over the default value (force and rollout rules).
	Value FlagValue `json:"value,omitempty"`
	// Coverage is the fraction of matching users included (0..1):
	// required for rollouts, optional for experiments (default 1).
	Coverage *float64 `json:"coverage,omitempty"`
	// HashAttribute is the attribute identifying a user (default "id").
	HashAttribute string `json:"hashAttribute,omitempty"`
	// Seed changes the hashing seed (default: the flag key or experiment key).
	Seed string `json:"seed,omitempty"`
	// Key is the experiment key (default: the flag key).
	Key string `json:"key,omitempty"`
	// Variations are the experiment arms.
	Variations []Variation `json:"variations,omitempty"`
}

// Variation is one experiment arm.
type Variation struct {
	Key    string    `json:"key,omitempty"`
	Name   string    `json:"name,omitempty"`
	Weight float64   `json:"weight"`
	Value  FlagValue `json:"value,omitempty"`
}

// ValidationError lists every problem found in a document.
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string {
	return "invalid feature flag configuration: " + strings.Join(e.Problems, "; ")
}

var flagKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_\-]{0,63}$`)

// Parse decodes and validates a feature-flag document.
func Parse(content []byte) (*Document, error) {
	var doc Document
	if err := json.Unmarshal(content, &doc); err != nil {
		return nil, &ValidationError{Problems: []string{"content is not valid JSON: " + err.Error()}}
	}
	if err := doc.Validate(); err != nil {
		return nil, err
	}
	return &doc, nil
}

// Validate checks the document against the AppConfig feature-flag rules and
// the OpenFlags extension rules.
func (d *Document) Validate() error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if d.Version != "1" {
		add(`"version" must be "1"`)
	}
	if d.Flags == nil {
		add(`"flags" is required`)
	}
	for _, key := range sortedKeys(d.Flags) {
		def := d.Flags[key]
		if !flagKeyPattern.MatchString(key) {
			add("flag key %q must start with a letter or underscore and contain only letters, digits, _ and - (max 64)", key)
		}
		for attr := range def.Attributes {
			if attr == "enabled" || strings.HasPrefix(attr, "_") {
				add("flag %q: attribute name %q is reserved", key, attr)
			}
		}
		value := d.Values[key]
		problems = append(problems, validateValue(key, "value", def, value, true)...)
		if def.OpenFlags != nil {
			problems = append(problems, validateTargeting(key, def, value)...)
		}
	}
	for key := range d.Values {
		if _, ok := d.Flags[key]; !ok {
			add("values contains %q, which is not defined in flags", key)
		}
	}
	if len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	return nil
}

func validateTargeting(key string, def FlagDefinition, base FlagValue) []string {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf("flag %q: ", key)+fmt.Sprintf(format, args...))
	}
	for env, v := range def.OpenFlags.Defaults {
		problems = append(problems, validateValue(key, "defaults["+env+"]", def, Merge(base, v), false)...)
	}
	ids := map[string]bool{}
	for i, r := range def.OpenFlags.Rules {
		where := fmt.Sprintf("rule %d", i+1)
		if r.ID != "" {
			if ids[r.ID] {
				add("%s: duplicate rule id %q", where, r.ID)
			}
			ids[r.ID] = true
		}
		if r.Coverage != nil && (*r.Coverage < 0 || *r.Coverage > 1) {
			add("%s: coverage must be between 0 and 1", where)
		}
		switch r.Type {
		case RuleForce, RuleRollout:
			if r.Value == nil {
				add("%s: value is required", where)
			}
			if r.Type == RuleRollout && r.Coverage == nil {
				add("%s: coverage is required for rollouts", where)
			}
			problems = append(problems, validateValue(key, where+" value", def, Merge(base, r.Value), false)...)
		case RuleExperiment:
			if len(r.Variations) < 2 {
				add("%s: experiments need at least 2 variations", where)
			}
			total := 0.0
			for j, v := range r.Variations {
				if v.Weight < 0 {
					add("%s: variation %d weight must be >= 0", where, j+1)
				}
				total += v.Weight
				problems = append(problems, validateValue(key, fmt.Sprintf("%s variation %d", where, j+1), def, Merge(base, v.Value), false)...)
			}
			if len(r.Variations) >= 2 && (total < 0.99 || total > 1.01) {
				add("%s: variation weights must add up to 1 (got %g)", where, total)
			}
		default:
			add("%s: type must be force, rollout or experiment (got %q)", where, r.Type)
		}
	}
	return problems
}

// validateValue checks a flag value against the flag's attribute
// constraints. strict also requires required attributes.
func validateValue(key, where string, def FlagDefinition, value FlagValue, strict bool) []string {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf("flag %q %s: ", key, where)+fmt.Sprintf(format, args...))
	}
	if value == nil {
		return nil
	}
	if e, ok := value["enabled"]; ok {
		if _, isBool := e.(bool); !isBool {
			add(`"enabled" must be a boolean`)
		}
	} else if strict {
		add(`"enabled" is required`)
	}
	for name, attr := range def.Attributes {
		v, ok := value[name]
		if !ok {
			if strict && attr.Constraints.Required && value["enabled"] == true {
				add("attribute %q is required", name)
			}
			continue
		}
		if msg := checkConstraint(attr.Constraints, v); msg != "" {
			add("attribute %q %s", name, msg)
		}
	}
	for name := range value {
		if name == "enabled" || strings.HasPrefix(name, "_") {
			continue
		}
		if _, ok := def.Attributes[name]; !ok {
			add("attribute %q is not defined", name)
		}
	}
	return problems
}

func checkConstraint(c Constraints, v any) string {
	switch c.Type {
	case "string":
		s, ok := v.(string)
		if !ok {
			return "must be a string"
		}
		if c.Pattern != "" {
			re, err := regexp.Compile(c.Pattern)
			if err != nil {
				return "has an invalid pattern constraint"
			}
			if !re.MatchString(s) {
				return fmt.Sprintf("must match %q", c.Pattern)
			}
		}
	case "number":
		f, ok := v.(float64)
		if !ok {
			return "must be a number"
		}
		if c.Minimum != nil && f < *c.Minimum {
			return fmt.Sprintf("must be >= %g", *c.Minimum)
		}
		if c.Maximum != nil && f > *c.Maximum {
			return fmt.Sprintf("must be <= %g", *c.Maximum)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return "must be a boolean"
		}
	case "string[]", "number[]":
		list, ok := v.([]any)
		if !ok {
			return "must be an array"
		}
		elem := Constraints{Type: strings.TrimSuffix(c.Type, "[]")}
		if c.Elements != nil {
			elem = *c.Elements
			elem.Type = strings.TrimSuffix(c.Type, "[]")
		}
		for _, item := range list {
			if msg := checkConstraint(elem, item); msg != "" {
				return "elements " + msg
			}
		}
	default:
		return fmt.Sprintf("has unknown type %q", c.Type)
	}
	if len(c.Enum) > 0 {
		for _, e := range c.Enum {
			if fmt.Sprint(e) == fmt.Sprint(v) {
				return ""
			}
		}
		return fmt.Sprintf("must be one of %v", c.Enum)
	}
	return ""
}

// Merge returns base with override's keys applied on top.
func Merge(base, override FlagValue) FlagValue {
	out := make(FlagValue, len(base)+len(override))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range override {
		out[k] = v
	}
	return out
}

// envMatches reports whether a per-environment key or list matches env.
func envMatches(candidates []string, env Environment) bool {
	if len(candidates) == 0 {
		return true
	}
	for _, c := range candidates {
		if c == env.Name || c == env.ID {
			return true
		}
	}
	return false
}

// Environment identifies the environment a document is resolved for.
type Environment struct {
	ID   string
	Name string
}

// rawDefault returns the value of key in env (per-environment default
// applied) before disabled flags are reduced.
func (d *Document) rawDefault(key string, env Environment) FlagValue {
	base := clean(d.Values[key])
	if _, ok := base["enabled"]; !ok {
		base["enabled"] = false
	}
	if t := d.Flags[key].OpenFlags; t != nil {
		if v, ok := t.Defaults[env.Name]; ok {
			base = Merge(base, clean(v))
		} else if v, ok := t.Defaults[env.ID]; ok {
			base = Merge(base, clean(v))
		}
	}
	return base
}

// DefaultValue returns the value of key in env (per-environment default
// applied). Like AppConfig, a disabled flag is reduced to {"enabled": false}.
func (d *Document) DefaultValue(key string, env Environment) FlagValue {
	return finalize(d.rawDefault(key, env))
}

// finalize reduces a disabled flag value to {"enabled": false}, the
// AppConfig retrieval format.
func finalize(v FlagValue) FlagValue {
	if v["enabled"] != true {
		return FlagValue{"enabled": false}
	}
	return v
}

// GrowthBookValue converts a flag value to the GrowthBook SDK convention,
// where a flag is "on" when its value is truthy: disabled flags become
// false, enabled flags without attributes become true, and enabled flags
// with attributes keep their value object.
func GrowthBookValue(v any) any {
	m, ok := v.(FlagValue)
	if !ok {
		return v
	}
	if m["enabled"] != true {
		return false
	}
	if len(m) == 1 {
		return true
	}
	return m
}

// StaticValues is the context-free view of the document served by
// AppConfigData: every flag's default value in env.
func (d *Document) StaticValues(env Environment) map[string]FlagValue {
	out := make(map[string]FlagValue, len(d.Flags))
	for key := range d.Flags {
		out[key] = d.DefaultValue(key, env)
	}
	return out
}

func clean(v FlagValue) FlagValue {
	out := make(FlagValue, len(v))
	for k, val := range v {
		if !strings.HasPrefix(k, "_") {
			out[k] = val
		}
	}
	return out
}

// Compile converts the document into GrowthBook-style feature definitions
// for env, ready for eval.Context. Feature values are flag value objects
// ({"enabled": true, ...attributes}).
func (d *Document) Compile(env Environment) map[string]eval.Feature {
	out := make(map[string]eval.Feature, len(d.Flags))
	for key, def := range d.Flags {
		base := d.rawDefault(key, env)
		feature := eval.Feature{DefaultValue: finalize(base)}
		if def.OpenFlags != nil {
			for i, r := range def.OpenFlags.Rules {
				if r.Disabled || !envMatches(r.Environments, env) {
					continue
				}
				feature.Rules = append(feature.Rules, compileRule(key, i, r, base))
			}
		}
		out[key] = feature
	}
	return out
}

// CompileGrowthBook is Compile with values converted by GrowthBookValue,
// for the GrowthBook-compatible SDK payload.
func (d *Document) CompileGrowthBook(env Environment) map[string]eval.Feature {
	features := d.Compile(env)
	for key, f := range features {
		f.DefaultValue = GrowthBookValue(f.DefaultValue)
		for i := range f.Rules {
			r := &f.Rules[i]
			if r.HasForce {
				r.Force = GrowthBookValue(r.Force)
			}
			for j := range r.Variations {
				r.Variations[j] = GrowthBookValue(r.Variations[j])
			}
		}
		features[key] = f
	}
	return features
}

func compileRule(flagKey string, index int, r Rule, base FlagValue) eval.Rule {
	id := r.ID
	if id == "" {
		id = fmt.Sprintf("rule-%d", index+1)
	}
	rule := eval.Rule{
		ID: id, Condition: r.Condition, HashAttribute: r.HashAttribute,
		Seed: r.Seed, HashVersion: eval.DefaultHashVersion,
	}
	switch r.Type {
	case RuleExperiment:
		rule.Key = r.Key
		if rule.Key == "" {
			rule.Key = flagKey
		}
		rule.Coverage = r.Coverage
		for i, v := range r.Variations {
			rule.Variations = append(rule.Variations, finalize(Merge(base, clean(v.Value))))
			rule.Weights = append(rule.Weights, v.Weight)
			key := v.Key
			if key == "" {
				key = fmt.Sprint(i)
			}
			rule.Meta = append(rule.Meta, eval.VariationMeta{Key: key, Name: v.Name})
		}
	default:
		rule.Force = finalize(Merge(base, clean(r.Value)))
		rule.HasForce = true
		if r.Type == RuleRollout {
			rule.Coverage = r.Coverage
		}
	}
	return rule
}

// Marshal encodes the document as indented JSON.
func (d *Document) Marshal() ([]byte, error) {
	return json.MarshalIndent(d, "", "  ")
}

// SortedFlagKeys returns the flag keys in alphabetical order.
func (d *Document) SortedFlagKeys() []string { return sortedKeys(d.Flags) }

// New returns an empty, valid feature-flag document.
func New() *Document {
	return &Document{Version: "1", Flags: map[string]FlagDefinition{}, Values: map[string]FlagValue{}}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
