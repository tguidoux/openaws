package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/flags"
	"github.com/tguidoux/openaws/pkgs/v1/flags/eval"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
)

// Condition builder operators offered by the rule form.
var conditionOperators = []struct{ Op, Label string }{
	{"$eq", "equals"}, {"$ne", "not equals"}, {"$in", "is in (comma list)"}, {"$nin", "is not in (comma list)"},
	{"$regex", "matches regex"}, {"$gt", ">"}, {"$gte", ">="}, {"$lt", "<"}, {"$lte", "<="},
	{"$vgte", "version >="}, {"$vlt", "version <"}, {"$exists", "exists"}, {"$notexists", "does not exist"},
}

type ruleView struct {
	Index int
	Rule  schema.Rule
	// Condition and Value are pretty-printed JSON.
	Condition string
	Value     string
}

func (h *handler) flagPage(w http.ResponseWriter, r *http.Request) {
	data, err := h.flagData(r, nil)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "flag.html", page(r, r.PathValue("flag"), "apps"), data)
}

func (h *handler) flagData(r *http.Request, evaluation map[string]any) (map[string]any, error) {
	appID, profileID, key := r.PathValue("app"), r.PathValue("profile"), r.PathValue("flag")
	data, err := h.profileData(appID, profileID)
	if err != nil {
		return nil, err
	}
	doc, err := h.engine.GetFlagDocument(appID, profileID)
	if err != nil {
		return nil, err
	}
	def, ok := doc.Document.Flags[key]
	if !ok {
		return nil, &flags.Error{Code: flags.CodeNotFound, Message: fmt.Sprintf("Flag %s not found", key)}
	}
	var rules []ruleView
	if def.OpenFlags != nil {
		for i, rule := range def.OpenFlags.Rules {
			rv := ruleView{Index: i, Rule: rule}
			if rule.Condition != nil {
				rv.Condition = flags.MarshalJSONValue(rule.Condition)
			}
			if rule.Value != nil {
				rv.Value = flags.MarshalJSONValue(rule.Value)
			}
			rules = append(rules, rv)
		}
	}
	var row flagRow
	for _, fr := range data["Flags"].([]flagRow) {
		if fr.Key == key {
			row = fr
		}
	}
	single := schema.New()
	single.Flags[key] = def
	single.Values[key] = doc.Document.Values[key]
	flagJSON, _ := json.MarshalIndent(map[string]any{"definition": def, "value": doc.Document.Values[key]}, "", "  ")
	attrs := ""
	if len(def.Attributes) > 0 {
		attrs = flags.MarshalJSONValue(def.Attributes)
	}
	value := doc.Document.Values[key]
	extra := map[string]any{}
	for k, v := range value {
		if k != "enabled" {
			extra[k] = v
		}
	}
	extraJSON := ""
	if len(extra) > 0 {
		extraJSON = flags.MarshalJSONValue(extra)
	}
	data["Key"], data["Def"], data["Row"], data["Rules"] = key, def, row, rules
	data["FlagJSON"], data["AttributesJSON"], data["ValueJSON"] = string(flagJSON), attrs, extraJSON
	data["Operators"] = conditionOperators
	data["Evaluation"] = evaluation
	return data, nil
}

// editFlag applies fn to one flag definition and stores a new version.
func (h *handler) editFlag(r *http.Request, description string, fn func(def *schema.FlagDefinition, value *schema.FlagValue) error) error {
	key := r.PathValue("flag")
	_, err := h.engine.EditFlags(uiCtx(r), r.PathValue("app"), r.PathValue("profile"), description, func(doc *schema.Document) error {
		def, ok := doc.Flags[key]
		if !ok {
			return &flags.Error{Code: flags.CodeNotFound, Message: fmt.Sprintf("Flag %s not found", key)}
		}
		value := doc.Values[key]
		if value == nil {
			value = schema.FlagValue{"enabled": false}
		}
		if err := fn(&def, &value); err != nil {
			return err
		}
		def.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		doc.Flags[key] = def
		doc.Values[key] = value
		return nil
	})
	return err
}

// toggleFlag flips a flag in one environment (or the default) and, when
// asked, deploys the new version to that environment immediately.
func (h *handler) toggleFlag(w http.ResponseWriter, r *http.Request) {
	appID, profileID, key := r.PathValue("app"), r.PathValue("profile"), r.PathValue("flag")
	enabled := r.FormValue("enabled") == "true"
	envID := r.FormValue("env")
	envName := ""
	if envID != "" {
		env, err := h.engine.GetEnvironment(appID, envID)
		if err != nil {
			redirect(w, r, h.profilePath(r), "", err)
			return
		}
		envName = env.Name
	}
	back := r.FormValue("back")
	if back == "" || !strings.HasPrefix(back, "/") || strings.HasPrefix(back, "//") {
		back = h.profilePath(r)
	}
	v, err := h.engine.SetFlagEnabled(uiCtx(r), appID, profileID, key, envName, enabled)
	if err != nil {
		redirect(w, r, back, "", err)
		return
	}
	state := map[bool]string{true: "on", false: "off"}[enabled]
	where := ""
	if envName != "" {
		where = " in " + envName
	}
	if envID != "" && r.FormValue("deploy") == "true" {
		if _, err := h.engine.Publish(uiCtx(r), appID, envID, profileID, v.VersionNumber, flags.StrategyInstant, v.Description); err != nil {
			redirect(w, r, back, "", err)
			return
		}
		redirect(w, r, back, fmt.Sprintf("%s turned %s%s and deployed (version %d)", key, state, where, v.VersionNumber), nil)
		return
	}
	redirect(w, r, back, fmt.Sprintf("%s turned %s%s (version %d, not deployed)", key, state, where, v.VersionNumber), nil)
}

func (h *handler) saveFlagSettings(w http.ResponseWriter, r *http.Request) {
	var attrs map[string]schema.Attribute
	var extra map[string]any
	if err := parseJSONField(r, "attributes", &attrs); err != nil {
		redirect(w, r, h.flagPath(r), "", err)
		return
	}
	if err := parseJSONField(r, "value", &extra); err != nil {
		redirect(w, r, h.flagPath(r), "", err)
		return
	}
	err := h.editFlag(r, "Update flag "+r.PathValue("flag"), func(def *schema.FlagDefinition, value *schema.FlagValue) error {
		def.Name = r.FormValue("name")
		def.Description = r.FormValue("description")
		def.Attributes = attrs
		if r.FormValue("deprecated") == "on" {
			def.Deprecation = map[string]any{"status": "planned"}
		} else {
			def.Deprecation = nil
		}
		v := schema.FlagValue{"enabled": r.FormValue("enabled") == "on"}
		for k, val := range extra {
			if k != "enabled" {
				v[k] = val
			}
		}
		*value = v
		return nil
	})
	redirect(w, r, h.flagPath(r), "Flag saved (not deployed yet)", err)
}

func (h *handler) saveFlagJSON(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Definition schema.FlagDefinition `json:"definition"`
		Value      schema.FlagValue      `json:"value"`
	}
	if err := parseJSONField(r, "json", &in); err != nil {
		redirect(w, r, h.flagPath(r), "", err)
		return
	}
	err := h.editFlag(r, "Edit flag "+r.PathValue("flag")+" (JSON)", func(def *schema.FlagDefinition, value *schema.FlagValue) error {
		createdAt := def.CreatedAt
		*def = in.Definition
		def.CreatedAt = createdAt
		*value = in.Value
		return nil
	})
	redirect(w, r, h.flagPath(r), "Flag saved (not deployed yet)", err)
}

func (h *handler) deleteFlag(w http.ResponseWriter, r *http.Request) {
	_, err := h.engine.DeleteFlag(uiCtx(r), r.PathValue("app"), r.PathValue("profile"), r.PathValue("flag"))
	if err != nil {
		redirect(w, r, h.flagPath(r), "", err)
		return
	}
	redirect(w, r, h.profilePath(r), "Flag deleted (not deployed yet)", nil)
}

// conditionFromForm builds a condition from the builder fields, or from
// the raw JSON field when it is filled.
func conditionFromForm(r *http.Request) (eval.Condition, error) {
	var cond eval.Condition
	if err := parseJSONField(r, "conditionJSON", &cond); err != nil {
		return nil, err
	}
	if cond != nil {
		return cond, nil
	}
	attrs, ops, values := r.Form["attr"], r.Form["op"], r.Form["val"]
	for i, attr := range attrs {
		attr = strings.TrimSpace(attr)
		if attr == "" || i >= len(ops) {
			continue
		}
		raw := ""
		if i < len(values) {
			raw = strings.TrimSpace(values[i])
		}
		if cond == nil {
			cond = eval.Condition{}
		}
		var expr any
		switch op := ops[i]; op {
		case "$exists":
			expr = map[string]any{"$exists": true}
		case "$notexists":
			expr = map[string]any{"$exists": false}
		case "$in", "$nin":
			var list []any
			for _, item := range strings.Split(raw, ",") {
				if item = strings.TrimSpace(item); item != "" {
					list = append(list, parseScalar(item))
				}
			}
			expr = map[string]any{op: list}
		case "$regex", "$vgte", "$vlt":
			expr = map[string]any{op: raw}
		default:
			expr = map[string]any{op: parseScalar(raw)}
		}
		if existing, ok := cond[attr].(map[string]any); ok {
			for k, v := range expr.(map[string]any) {
				existing[k] = v
			}
		} else {
			cond[attr] = expr
		}
	}
	return cond, nil
}

// parseScalar turns form text into a number, boolean or string.
func parseScalar(s string) any {
	if s == "true" {
		return true
	}
	if s == "false" {
		return false
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	return strings.Trim(s, `"`)
}

func (h *handler) addRule(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		redirect(w, r, h.flagPath(r), "", err)
		return
	}
	rule, err := ruleFromForm(r)
	if err != nil {
		redirect(w, r, h.flagPath(r), "", err)
		return
	}
	err = h.editFlag(r, "Add rule to "+r.PathValue("flag"), func(def *schema.FlagDefinition, _ *schema.FlagValue) error {
		if def.OpenFlags == nil {
			def.OpenFlags = &schema.Targeting{}
		}
		if rule.ID == "" {
			rule.ID = fmt.Sprintf("rule-%d", len(def.OpenFlags.Rules)+1)
		}
		def.OpenFlags.Rules = append(def.OpenFlags.Rules, rule)
		return nil
	})
	redirect(w, r, h.flagPath(r), "Rule added (not deployed yet)", err)
}

func ruleFromForm(r *http.Request) (schema.Rule, error) {
	rule := schema.Rule{ID: strings.TrimSpace(r.FormValue("id")), Type: r.FormValue("type"),
		Description: r.FormValue("description"), HashAttribute: strings.TrimSpace(r.FormValue("hashAttribute"))}
	cond, err := conditionFromForm(r)
	if err != nil {
		return rule, err
	}
	rule.Condition = cond
	rule.Environments = r.Form["environments"]
	enabled := r.FormValue("ruleEnabled") != "off"
	var extra schema.FlagValue
	if err := parseJSONField(r, "ruleValue", &extra); err != nil {
		return rule, err
	}
	switch rule.Type {
	case schema.RuleForce, schema.RuleRollout:
		rule.Value = schema.Merge(extra, schema.FlagValue{"enabled": enabled})
		if rule.Type == schema.RuleRollout {
			pct, err := strconv.ParseFloat(r.FormValue("percentage"), 64)
			if err != nil || pct < 0 || pct > 100 {
				return rule, fmt.Errorf("rollout percentage must be between 0 and 100")
			}
			c := pct / 100
			rule.Coverage = &c
		}
	case schema.RuleExperiment:
		rule.Key = strings.TrimSpace(r.FormValue("experimentKey"))
		if err := parseJSONField(r, "variations", &rule.Variations); err != nil {
			return rule, err
		}
		if pct := r.FormValue("percentage"); pct != "" {
			p, err := strconv.ParseFloat(pct, 64)
			if err != nil || p < 0 || p > 100 {
				return rule, fmt.Errorf("experiment coverage must be between 0 and 100")
			}
			c := p / 100
			rule.Coverage = &c
		}
	default:
		return rule, fmt.Errorf("unknown rule type %q", rule.Type)
	}
	return rule, nil
}

// ruleAction moves, toggles or deletes a rule.
func (h *handler) ruleAction(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		redirect(w, r, h.flagPath(r), "", fmt.Errorf("invalid rule index"))
		return
	}
	action := r.PathValue("action")
	err = h.editFlag(r, fmt.Sprintf("%s rule %d of %s", action, index+1, r.PathValue("flag")), func(def *schema.FlagDefinition, _ *schema.FlagValue) error {
		if def.OpenFlags == nil || index < 0 || index >= len(def.OpenFlags.Rules) {
			return fmt.Errorf("rule %d not found", index+1)
		}
		rules := def.OpenFlags.Rules
		switch action {
		case "up":
			if index > 0 {
				rules[index-1], rules[index] = rules[index], rules[index-1]
			}
		case "down":
			if index < len(rules)-1 {
				rules[index+1], rules[index] = rules[index], rules[index+1]
			}
		case "toggle":
			rules[index].Disabled = !rules[index].Disabled
		case "delete":
			def.OpenFlags.Rules = append(rules[:index], rules[index+1:]...)
		default:
			return fmt.Errorf("unknown action %q", action)
		}
		return nil
	})
	redirect(w, r, h.flagPath(r), "Rules updated (not deployed yet)", err)
}

// evaluateFlag is the "test evaluation" panel: it evaluates the flag for
// the given attributes in one environment, against the latest or the
// deployed version.
func (h *handler) evaluateFlag(w http.ResponseWriter, r *http.Request) {
	var attrs eval.Attributes
	evaluation := map[string]any{"Attributes": r.FormValue("attributes"), "Env": r.FormValue("env"), "Source": r.FormValue("source")}
	if err := parseJSONField(r, "attributes", &attrs); err != nil {
		evaluation["Error"] = err.Error()
	} else {
		res, err := h.engine.Evaluate(flags.EvaluationRequest{
			Application: r.PathValue("app"), Environment: r.FormValue("env"), Profile: r.PathValue("profile"),
			Attributes: attrs, Flags: []string{r.PathValue("flag")}, UseLatest: r.FormValue("source") != "deployed",
		})
		if err != nil {
			evaluation["Error"] = flags.AsError(err).Message
		} else {
			f := res.Flags[r.PathValue("flag")]
			evaluation["Result"] = f
			evaluation["Version"] = res.ConfigurationVersion
			evaluation["ResultJSON"] = flags.MarshalJSONValue(f)
		}
	}
	data, err := h.flagData(r, evaluation)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "flag.html", page(r, r.PathValue("flag"), "apps"), data)
}
