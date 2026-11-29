package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/flags"
	"github.com/tguidoux/openaws/pkgs/v1/flags/eval"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
)

func (h *Handler) registerExtensions() {
	p := ExtensionPrefix
	flagsPath := p + "applications/{app}/profiles/{profile}/flags"
	h.handle("GET "+flagsPath, "OpenFlags.GetFlags", h.getFlags)
	h.handle("PUT "+flagsPath, "OpenFlags.PutFlags", h.putFlags)
	h.handle("PUT "+flagsPath+"/{flag}", "OpenFlags.PutFlag", h.putFlag)
	h.handle("DELETE "+flagsPath+"/{flag}", "OpenFlags.DeleteFlag", h.deleteFlag)
	h.handle("POST "+flagsPath+"/{flag}/toggle", "OpenFlags.ToggleFlag", h.toggleFlag)
	h.handle("POST "+p+"applications/{app}/environments/{env}/profiles/{profile}/publish", "OpenFlags.Publish", h.publish)
	h.handle("GET "+p+"applications/{app}/profiles/{profile}/diff", "OpenFlags.DiffVersions", h.diffVersions)

	h.handle("POST "+p+"evaluate", "OpenFlags.Evaluate", h.evaluate)
	h.raw("GET "+p+"payload/{app}/{env}/{profile}", "OpenFlags.GetPayload", h.getPayload)

	h.handle("GET "+p+"applications/{app}/sdkkeys", "OpenFlags.ListSDKKeys", h.listSDKKeys)
	h.handle("POST "+p+"applications/{app}/sdkkeys", "OpenFlags.CreateSDKKey", h.createSDKKey)
	h.handle("DELETE "+p+"applications/{app}/sdkkeys/{id}", "OpenFlags.DeleteSDKKey", h.deleteSDKKey)

	h.handle("GET "+p+"audit", "OpenFlags.ListAudit", h.listAudit)

	// SDK-key authenticated endpoints (no SigV4; browsers and mobile apps).
	h.raw("GET "+SDKPrefix+"{key}", "OpenFlags.SDKPayload", h.sdkPayload)
	h.raw("POST "+SDKPrefix+"{key}/evaluate", "OpenFlags.SDKEvaluate", h.sdkEvaluate)
	h.raw("OPTIONS "+SDKPrefix+"{key}", "OpenFlags.SDKPreflight", h.sdkPreflight)
	h.raw("OPTIONS "+SDKPrefix+"{key}/evaluate", "OpenFlags.SDKPreflight", h.sdkPreflight)
	h.raw("GET "+GrowthBookPrefix+"{key}", "OpenFlags.SDKPayload", h.sdkPayload)
	h.raw("OPTIONS "+GrowthBookPrefix+"{key}", "OpenFlags.SDKPreflight", h.sdkPreflight)
}

// resolveProfile resolves application and profile path identifiers, which
// may be IDs or names.
func (h *Handler) resolveProfile(app, profile string) (*flags.Target, error) {
	var t flags.Target
	err := h.engine.Store().View(func(r kvReader) error {
		var err error
		if t.Application, err = h.engine.ResolveApplication(r, app); err != nil {
			return err
		}
		t.Profile, err = h.engine.ResolveProfile(r, t.Application.Id, profile)
		return err
	})
	return &t, err
}

// resolveApp resolves an application path identifier (ID or name).
func (h *Handler) resolveApp(app string) (*flags.Application, error) {
	var out *flags.Application
	err := h.engine.Store().View(func(r kvReader) error {
		var err error
		out, err = h.engine.ResolveApplication(r, app)
		return err
	})
	return out, err
}

type flagsDocument struct {
	ApplicationId          string           `json:"applicationId"`
	ConfigurationProfileId string           `json:"configurationProfileId"`
	VersionNumber          int              `json:"versionNumber"`
	Document               *schema.Document `json:"document"`
}

func (h *Handler) getFlags(_ context.Context, r *http.Request) (int, any, error) {
	t, err := h.resolveProfile(r.PathValue("app"), r.PathValue("profile"))
	if err != nil {
		return 0, nil, err
	}
	d, err := h.engine.GetFlagDocument(t.Application.Id, t.Profile.Id)
	if err != nil {
		return 0, nil, err
	}
	out := flagsDocument{ApplicationId: t.Application.Id, ConfigurationProfileId: t.Profile.Id, Document: d.Document}
	if d.Version != nil {
		out.VersionNumber = d.Version.VersionNumber
	}
	return http.StatusOK, out, nil
}

// versionResult is returned by every edit: the hosted version it created.
type versionResult struct {
	ApplicationId          string `json:"applicationId"`
	ConfigurationProfileId string `json:"configurationProfileId"`
	VersionNumber          int    `json:"versionNumber"`
	Description            string `json:"description,omitempty"`
	// Deployment is set when the edit was deployed.
	Deployment *flags.Deployment `json:"deployment,omitempty"`
}

func newVersionResult(v *flags.HostedConfigurationVersion) versionResult {
	return versionResult{ApplicationId: v.ApplicationId, ConfigurationProfileId: v.ConfigurationProfileId,
		VersionNumber: v.VersionNumber, Description: v.Description}
}

func (h *Handler) putFlags(ctx context.Context, r *http.Request) (int, any, error) {
	t, err := h.resolveProfile(r.PathValue("app"), r.PathValue("profile"))
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Document    *schema.Document `json:"document"`
		Description string           `json:"description"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	if in.Document == nil {
		return 0, nil, badRequest("document is required")
	}
	v, err := h.engine.EditFlags(ctx, t.Application.Id, t.Profile.Id, in.Description, func(doc *schema.Document) error {
		*doc = *in.Document
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, newVersionResult(v), nil
}

func (h *Handler) putFlag(ctx context.Context, r *http.Request) (int, any, error) {
	t, err := h.resolveProfile(r.PathValue("app"), r.PathValue("profile"))
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Definition schema.FlagDefinition `json:"definition"`
		Value      schema.FlagValue      `json:"value"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	v, err := h.engine.PutFlag(ctx, t.Application.Id, t.Profile.Id, r.PathValue("flag"), in.Definition, in.Value)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, newVersionResult(v), nil
}

func (h *Handler) deleteFlag(ctx context.Context, r *http.Request) (int, any, error) {
	t, err := h.resolveProfile(r.PathValue("app"), r.PathValue("profile"))
	if err != nil {
		return 0, nil, err
	}
	v, err := h.engine.DeleteFlag(ctx, t.Application.Id, t.Profile.Id, r.PathValue("flag"))
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, newVersionResult(v), nil
}

// toggleFlag turns a flag on/off, optionally in one environment only, and
// optionally deploys the new version right away (one-click toggle).
func (h *Handler) toggleFlag(ctx context.Context, r *http.Request) (int, any, error) {
	t, err := h.resolveProfile(r.PathValue("app"), r.PathValue("profile"))
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Enabled     bool   `json:"enabled"`
		Environment string `json:"environment"`
		Deploy      bool   `json:"deploy"`
		Strategy    string `json:"deploymentStrategyId"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	var env *flags.Environment
	if in.Environment != "" {
		err := h.engine.Store().View(func(rd kvReader) error {
			var err error
			env, err = h.engine.ResolveEnvironment(rd, t.Application.Id, in.Environment)
			return err
		})
		if err != nil {
			return 0, nil, err
		}
	} else if in.Deploy {
		return 0, nil, badRequest("environment is required to deploy")
	}
	envName := ""
	if env != nil {
		envName = env.Name
	}
	v, err := h.engine.SetFlagEnabled(ctx, t.Application.Id, t.Profile.Id, r.PathValue("flag"), envName, in.Enabled)
	if err != nil {
		return 0, nil, err
	}
	out := newVersionResult(v)
	if in.Deploy {
		if out.Deployment, err = h.engine.Publish(ctx, t.Application.Id, env.Id, t.Profile.Id, v.VersionNumber, in.Strategy, v.Description); err != nil {
			return 0, nil, err
		}
	}
	return http.StatusOK, out, nil
}

func (h *Handler) publish(ctx context.Context, r *http.Request) (int, any, error) {
	target, err := h.engine.ResolveTarget(r.PathValue("app"), r.PathValue("env"), r.PathValue("profile"))
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		VersionNumber        int    `json:"versionNumber"`
		DeploymentStrategyId string `json:"deploymentStrategyId"`
		Description          string `json:"description"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	d, err := h.engine.Publish(ctx, target.Application.Id, target.Environment.Id, target.Profile.Id, in.VersionNumber, in.DeploymentStrategyId, in.Description)
	return http.StatusCreated, d, err
}

func (h *Handler) diffVersions(_ context.Context, r *http.Request) (int, any, error) {
	t, err := h.resolveProfile(r.PathValue("app"), r.PathValue("profile"))
	if err != nil {
		return 0, nil, err
	}
	from, err := queryInt(r, "from")
	if err != nil {
		return 0, nil, err
	}
	to, err := queryInt(r, "to")
	if err != nil {
		return 0, nil, err
	}
	if to == 0 {
		return 0, nil, badRequest("to is required")
	}
	d, err := h.engine.DiffVersions(t.Application.Id, t.Profile.Id, from, to)
	return http.StatusOK, d, err
}

// evaluateBody is the input of the evaluation endpoints.
type evaluateBody struct {
	Application      string          `json:"application"`
	Environment      string          `json:"environment"`
	Profile          string          `json:"profile"`
	Attributes       eval.Attributes `json:"attributes"`
	Flags            []string        `json:"flags"`
	UseLatest        bool            `json:"useLatest"`
	ForcedVariations map[string]int  `json:"forcedVariations"`
}

func (h *Handler) runEvaluation(req flags.EvaluationRequest) (*flags.EvaluationResult, error) {
	res, err := h.engine.Evaluate(req)
	if err != nil {
		return nil, err
	}
	for k, f := range res.Flags {
		evaluationsTotal.WithLabelValues(k, string(f.Source)).Inc()
	}
	return res, nil
}

func (h *Handler) evaluate(_ context.Context, r *http.Request) (int, any, error) {
	var in evaluateBody
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	if in.Application == "" || in.Environment == "" || in.Profile == "" {
		return 0, nil, badRequest("application, environment and profile are required")
	}
	res, err := h.runEvaluation(flags.EvaluationRequest{Application: in.Application, Environment: in.Environment,
		Profile: in.Profile, Attributes: in.Attributes, Flags: in.Flags, UseLatest: in.UseLatest, ForcedVariations: in.ForcedVariations})
	return http.StatusOK, res, err
}

// writePayload writes an SDK payload with an ETag, answering 304 when the
// client already has it.
func writePayload(w http.ResponseWriter, r *http.Request, api string, p *flags.SDKPayload) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	if match := r.Header.Get("If-None-Match"); match != "" && match == etag {
		configurationPollsTotal.WithLabelValues(api, "unchanged").Inc()
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	configurationPollsTotal.WithLabelValues(api, "changed").Inc()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return nil
}

func wantsGrowthBookFormat(r *http.Request) bool {
	return r.URL.Query().Get("format") != "appconfig"
}

func (h *Handler) getPayload(w http.ResponseWriter, r *http.Request) error {
	p, err := h.engine.BuildSDKPayload(r.PathValue("app"), r.PathValue("env"), r.PathValue("profile"), wantsGrowthBookFormat(r))
	if err != nil {
		return err
	}
	return writePayload(w, r, "payload", p)
}

// sdkKeyView is an SDK key as returned by the API (never its hash).
type sdkKeyView struct {
	ID                     string      `json:"id"`
	Prefix                 string      `json:"prefix"`
	Description            string      `json:"description,omitempty"`
	ApplicationId          string      `json:"applicationId"`
	EnvironmentId          string      `json:"environmentId"`
	ConfigurationProfileId string      `json:"configurationProfileId"`
	CreatedAt              *flags.Time `json:"createdAt"`
	CreatedBy              string      `json:"createdBy,omitempty"`
}

func newSDKKeyView(k flags.SDKKey) sdkKeyView {
	return sdkKeyView{ID: k.ID, Prefix: k.Prefix, Description: k.Description, ApplicationId: k.ApplicationId,
		EnvironmentId: k.EnvironmentId, ConfigurationProfileId: k.ConfigurationProfileId, CreatedAt: k.CreatedAt, CreatedBy: k.CreatedBy}
}

func (h *Handler) listSDKKeys(_ context.Context, r *http.Request) (int, any, error) {
	app, err := h.resolveApp(r.PathValue("app"))
	if err != nil {
		return 0, nil, err
	}
	keys, err := h.engine.ListSDKKeys(app.Id)
	if err != nil {
		return 0, nil, err
	}
	items := make([]sdkKeyView, 0, len(keys))
	for _, k := range keys {
		items = append(items, newSDKKeyView(k))
	}
	return http.StatusOK, map[string]any{"items": items}, nil
}

func (h *Handler) createSDKKey(ctx context.Context, r *http.Request) (int, any, error) {
	var in struct {
		Environment string `json:"environment"`
		Profile     string `json:"profile"`
		Description string `json:"description"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	t, err := h.engine.ResolveTarget(r.PathValue("app"), in.Environment, in.Profile)
	if err != nil {
		return 0, nil, err
	}
	rec, plain, err := h.engine.CreateSDKKey(ctx, t.Application.Id, t.Environment.Id, t.Profile.Id, in.Description)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, map[string]any{"sdkKey": plain, "key": newSDKKeyView(*rec)}, nil
}

func (h *Handler) deleteSDKKey(ctx context.Context, r *http.Request) (int, any, error) {
	app, err := h.resolveApp(r.PathValue("app"))
	if err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, h.engine.DeleteSDKKey(ctx, app.Id, r.PathValue("id"))
}

func (h *Handler) listAudit(_ context.Context, r *http.Request) (int, any, error) {
	limit, err := queryInt(r, "limit")
	if err != nil {
		return 0, nil, err
	}
	q := r.URL.Query()
	events, err := h.engine.ListAudit(flags.AuditFilter{ApplicationId: q.Get("application"), ResourceID: q.Get("resource"), Limit: limit})
	return http.StatusOK, map[string]any{"items": events}, err
}

// setCORS allows browser SDKs to call the SDK endpoints.
func (h *Handler) setCORS(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return
	}
	allowed := len(h.corsOrigins) == 0 || slices.Contains(h.corsOrigins, "*") || slices.Contains(h.corsOrigins, origin)
	if !allowed {
		return
	}
	if len(h.corsOrigins) == 0 || slices.Contains(h.corsOrigins, "*") {
		w.Header().Set("Access-Control-Allow-Origin", "*")
	} else {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Add("Vary", "Origin")
	}
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, If-None-Match")
	w.Header().Set("Access-Control-Expose-Headers", "ETag")
	w.Header().Set("Access-Control-Max-Age", "600")
}

func (h *Handler) sdkPreflight(w http.ResponseWriter, r *http.Request) error {
	h.setCORS(w, r)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) lookupKey(r *http.Request) (*flags.SDKKey, error) {
	key, err := h.engine.LookupSDKKey(strings.TrimSpace(r.PathValue("key")))
	if err != nil {
		// Do not reveal whether a key exists in a revoked/unknown state.
		return nil, &apiError{Status: http.StatusUnauthorized, Code: "UnauthorizedException", Message: "Invalid SDK key"}
	}
	return key, nil
}

func (h *Handler) sdkPayload(w http.ResponseWriter, r *http.Request) error {
	h.setCORS(w, r)
	key, err := h.lookupKey(r)
	if err != nil {
		return err
	}
	p, err := h.engine.BuildSDKPayload(key.ApplicationId, key.EnvironmentId, key.ConfigurationProfileId, wantsGrowthBookFormat(r))
	if err != nil {
		return err
	}
	return writePayload(w, r, "sdk", p)
}

// sdkEvaluate evaluates flags remotely for clients that should not receive
// the targeting rules (remote evaluation).
func (h *Handler) sdkEvaluate(w http.ResponseWriter, r *http.Request) error {
	h.setCORS(w, r)
	key, err := h.lookupKey(r)
	if err != nil {
		return err
	}
	var in evaluateBody
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	res, err := h.runEvaluation(flags.EvaluationRequest{Application: key.ApplicationId, Environment: key.EnvironmentId,
		Profile: key.ConfigurationProfileId, Attributes: in.Attributes, Flags: in.Flags})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}
