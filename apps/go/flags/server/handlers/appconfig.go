package handlers

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/flags"
)

// Wire shapes that differ from the stored models.

type listOutput[T any] struct {
	Items     []T    `json:"Items"`
	NextToken string `json:"NextToken,omitempty"`
}

func list[T any](p flags.Page[T]) listOutput[T] {
	return listOutput[T]{Items: p.Items, NextToken: p.NextToken}
}

type profileSummary struct {
	ApplicationId  string   `json:"ApplicationId"`
	Id             string   `json:"Id"`
	Name           string   `json:"Name"`
	LocationUri    string   `json:"LocationUri"`
	ValidatorTypes []string `json:"ValidatorTypes,omitempty"`
	Type           string   `json:"Type"`
}

type versionSummary struct {
	ApplicationId          string `json:"ApplicationId"`
	ConfigurationProfileId string `json:"ConfigurationProfileId"`
	VersionNumber          int    `json:"VersionNumber"`
	Description            string `json:"Description,omitempty"`
	ContentType            string `json:"ContentType"`
	VersionLabel           string `json:"VersionLabel,omitempty"`
}

type deploymentSummary struct {
	DeploymentNumber            int         `json:"DeploymentNumber"`
	ConfigurationName           string      `json:"ConfigurationName"`
	ConfigurationVersion        string      `json:"ConfigurationVersion"`
	DeploymentDurationInMinutes int         `json:"DeploymentDurationInMinutes"`
	GrowthType                  string      `json:"GrowthType"`
	GrowthFactor                float64     `json:"GrowthFactor"`
	FinalBakeTimeInMinutes      int         `json:"FinalBakeTimeInMinutes"`
	State                       string      `json:"State"`
	PercentageComplete          float64     `json:"PercentageComplete"`
	StartedAt                   *flags.Time `json:"StartedAt,omitempty"`
	CompletedAt                 *flags.Time `json:"CompletedAt,omitempty"`
	VersionLabel                string      `json:"VersionLabel,omitempty"`
}

func (h *Handler) registerAppConfig() {
	// Applications
	h.handle("POST /applications", "CreateApplication", h.createApplication)
	h.handle("GET /applications", "ListApplications", h.listApplications)
	h.handle("GET /applications/{ApplicationId}", "GetApplication", h.getApplication)
	h.handle("PATCH /applications/{ApplicationId}", "UpdateApplication", h.updateApplication)
	h.handle("DELETE /applications/{ApplicationId}", "DeleteApplication", h.deleteApplication)

	// Environments
	h.handle("POST /applications/{ApplicationId}/environments", "CreateEnvironment", h.createEnvironment)
	h.handle("GET /applications/{ApplicationId}/environments", "ListEnvironments", h.listEnvironments)
	h.handle("GET /applications/{ApplicationId}/environments/{EnvironmentId}", "GetEnvironment", h.getEnvironment)
	h.handle("PATCH /applications/{ApplicationId}/environments/{EnvironmentId}", "UpdateEnvironment", h.updateEnvironment)
	h.handle("DELETE /applications/{ApplicationId}/environments/{EnvironmentId}", "DeleteEnvironment", h.deleteEnvironment)

	// Configuration profiles
	h.handle("POST /applications/{ApplicationId}/configurationprofiles", "CreateConfigurationProfile", h.createProfile)
	h.handle("GET /applications/{ApplicationId}/configurationprofiles", "ListConfigurationProfiles", h.listProfiles)
	h.handle("GET /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}", "GetConfigurationProfile", h.getProfile)
	h.handle("PATCH /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}", "UpdateConfigurationProfile", h.updateProfile)
	h.handle("DELETE /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}", "DeleteConfigurationProfile", h.deleteProfile)
	h.handle("POST /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}/validators", "ValidateConfiguration", h.validateConfiguration)

	// Hosted configuration versions
	versions := "/applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}/hostedconfigurationversions"
	h.raw("POST "+versions, "CreateHostedConfigurationVersion", h.createVersion)
	h.handle("GET "+versions, "ListHostedConfigurationVersions", h.listVersions)
	h.raw("GET "+versions+"/{VersionNumber}", "GetHostedConfigurationVersion", h.getVersion)
	h.handle("DELETE "+versions+"/{VersionNumber}", "DeleteHostedConfigurationVersion", h.deleteVersion)

	// Deployment strategies (AWS really uses "deployementstrategies" for Delete)
	h.handle("POST /deploymentstrategies", "CreateDeploymentStrategy", h.createStrategy)
	h.handle("GET /deploymentstrategies", "ListDeploymentStrategies", h.listStrategies)
	h.handle("GET /deploymentstrategies/{DeploymentStrategyId}", "GetDeploymentStrategy", h.getStrategy)
	h.handle("PATCH /deploymentstrategies/{DeploymentStrategyId}", "UpdateDeploymentStrategy", h.updateStrategy)
	h.handle("DELETE /deployementstrategies/{DeploymentStrategyId}", "DeleteDeploymentStrategy", h.deleteStrategy)
	h.handle("DELETE /deploymentstrategies/{DeploymentStrategyId}", "DeleteDeploymentStrategy", h.deleteStrategy)

	// Deployments
	deployments := "/applications/{ApplicationId}/environments/{EnvironmentId}/deployments"
	h.handle("POST "+deployments, "StartDeployment", h.startDeployment)
	h.handle("GET "+deployments, "ListDeployments", h.listDeployments)
	h.handle("GET "+deployments+"/{DeploymentNumber}", "GetDeployment", h.getDeployment)
	h.handle("DELETE "+deployments+"/{DeploymentNumber}", "StopDeployment", h.stopDeployment)

	// Legacy configuration retrieval
	h.raw("GET /applications/{Application}/environments/{Environment}/configurations/{Configuration}", "GetConfiguration", h.getConfiguration)

	// Tags
	h.handle("POST /tags/{ResourceArn}", "TagResource", h.tagResource)
	h.handle("DELETE /tags/{ResourceArn}", "UntagResource", h.untagResource)
	h.handle("GET /tags/{ResourceArn}", "ListTagsForResource", h.listTags)
}

// ---------------------------------------------------------------------------
// Applications
// ---------------------------------------------------------------------------

func (h *Handler) createApplication(ctx context.Context, r *http.Request) (int, any, error) {
	var in struct {
		Name        string
		Description string
		Tags        map[string]string
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	app, err := h.engine.CreateApplication(ctx, in.Name, in.Description, in.Tags)
	return http.StatusCreated, app, err
}

func (h *Handler) listApplications(_ context.Context, r *http.Request) (int, any, error) {
	max, err := queryInt(r, "max_results")
	if err != nil {
		return 0, nil, err
	}
	page, err := h.engine.ListApplications(max, r.URL.Query().Get("next_token"))
	return http.StatusOK, list(page), err
}

func (h *Handler) getApplication(_ context.Context, r *http.Request) (int, any, error) {
	app, err := h.engine.GetApplication(r.PathValue("ApplicationId"))
	return http.StatusOK, app, err
}

func (h *Handler) updateApplication(ctx context.Context, r *http.Request) (int, any, error) {
	var in struct {
		Name        *string
		Description *string
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	app, err := h.engine.UpdateApplication(ctx, r.PathValue("ApplicationId"), in.Name, in.Description)
	return http.StatusOK, app, err
}

func (h *Handler) deleteApplication(ctx context.Context, r *http.Request) (int, any, error) {
	return http.StatusNoContent, nil, h.engine.DeleteApplication(ctx, r.PathValue("ApplicationId"))
}

// ---------------------------------------------------------------------------
// Environments
// ---------------------------------------------------------------------------

func (h *Handler) createEnvironment(ctx context.Context, r *http.Request) (int, any, error) {
	var in struct {
		Name        string
		Description string
		Monitors    []flags.Monitor
		Tags        map[string]string
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	env, err := h.engine.CreateEnvironment(ctx, r.PathValue("ApplicationId"), in.Name, in.Description, in.Monitors, in.Tags)
	return http.StatusCreated, env, err
}

func (h *Handler) listEnvironments(_ context.Context, r *http.Request) (int, any, error) {
	max, err := queryInt(r, "max_results")
	if err != nil {
		return 0, nil, err
	}
	page, err := h.engine.ListEnvironments(r.PathValue("ApplicationId"), max, r.URL.Query().Get("next_token"))
	return http.StatusOK, list(page), err
}

func (h *Handler) getEnvironment(_ context.Context, r *http.Request) (int, any, error) {
	env, err := h.engine.GetEnvironment(r.PathValue("ApplicationId"), r.PathValue("EnvironmentId"))
	return http.StatusOK, env, err
}

func (h *Handler) updateEnvironment(ctx context.Context, r *http.Request) (int, any, error) {
	var in struct {
		Name        *string
		Description *string
		Monitors    []flags.Monitor
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	env, err := h.engine.UpdateEnvironment(ctx, r.PathValue("ApplicationId"), r.PathValue("EnvironmentId"), in.Name, in.Description, in.Monitors)
	return http.StatusOK, env, err
}

func (h *Handler) deleteEnvironment(ctx context.Context, r *http.Request) (int, any, error) {
	return http.StatusNoContent, nil, h.engine.DeleteEnvironment(ctx, r.PathValue("ApplicationId"), r.PathValue("EnvironmentId"))
}

// ---------------------------------------------------------------------------
// Configuration profiles
// ---------------------------------------------------------------------------

func (h *Handler) createProfile(ctx context.Context, r *http.Request) (int, any, error) {
	var in struct {
		Name             string
		Description      string
		LocationUri      string
		RetrievalRoleArn string
		Validators       []flags.Validator
		Tags             map[string]string
		Type             string
		KmsKeyIdentifier string
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	p, err := h.engine.CreateConfigurationProfile(ctx, r.PathValue("ApplicationId"), flags.CreateProfileInput{
		Name: in.Name, Description: in.Description, LocationUri: in.LocationUri, RetrievalRoleArn: in.RetrievalRoleArn,
		Validators: in.Validators, Type: in.Type, KmsKeyIdentifier: in.KmsKeyIdentifier, Tags: in.Tags,
	})
	return http.StatusCreated, p, err
}

func (h *Handler) listProfiles(_ context.Context, r *http.Request) (int, any, error) {
	max, err := queryInt(r, "max_results")
	if err != nil {
		return 0, nil, err
	}
	page, err := h.engine.ListConfigurationProfiles(r.PathValue("ApplicationId"), r.URL.Query().Get("type"), max, r.URL.Query().Get("next_token"))
	if err != nil {
		return 0, nil, err
	}
	out := listOutput[profileSummary]{Items: []profileSummary{}, NextToken: page.NextToken}
	for _, p := range page.Items {
		s := profileSummary{ApplicationId: p.ApplicationId, Id: p.Id, Name: p.Name, LocationUri: p.LocationUri, Type: p.Type}
		for _, v := range p.Validators {
			s.ValidatorTypes = append(s.ValidatorTypes, v.Type)
		}
		out.Items = append(out.Items, s)
	}
	return http.StatusOK, out, nil
}

func (h *Handler) getProfile(_ context.Context, r *http.Request) (int, any, error) {
	p, err := h.engine.GetConfigurationProfile(r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId"))
	return http.StatusOK, p, err
}

func (h *Handler) updateProfile(ctx context.Context, r *http.Request) (int, any, error) {
	var in struct {
		Name             *string
		Description      *string
		RetrievalRoleArn *string
		Validators       []flags.Validator
		KmsKeyIdentifier *string
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	p, err := h.engine.UpdateConfigurationProfile(ctx, r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId"), flags.UpdateProfileInput{
		Name: in.Name, Description: in.Description, RetrievalRoleArn: in.RetrievalRoleArn,
		Validators: in.Validators, KmsKeyIdentifier: in.KmsKeyIdentifier,
	})
	return http.StatusOK, p, err
}

func (h *Handler) deleteProfile(ctx context.Context, r *http.Request) (int, any, error) {
	return http.StatusNoContent, nil, h.engine.DeleteConfigurationProfile(ctx, r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId"))
}

func (h *Handler) validateConfiguration(_ context.Context, r *http.Request) (int, any, error) {
	version := r.URL.Query().Get("configuration_version")
	if version == "" {
		return 0, nil, badRequest("configuration_version is required")
	}
	return http.StatusNoContent, nil, h.engine.ValidateConfiguration(r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId"), version)
}

// ---------------------------------------------------------------------------
// Hosted configuration versions
// ---------------------------------------------------------------------------

// writeVersion writes a HostedConfigurationVersion: metadata in headers,
// content as the raw body (restJson1 payload member).
func writeVersion(w http.ResponseWriter, status int, v *flags.HostedConfigurationVersion) {
	hdr := w.Header()
	hdr.Set("Application-Id", v.ApplicationId)
	hdr.Set("Configuration-Profile-Id", v.ConfigurationProfileId)
	hdr.Set("Version-Number", strconv.Itoa(v.VersionNumber))
	if v.Description != "" {
		hdr.Set("Description", v.Description)
	}
	if v.VersionLabel != "" {
		hdr.Set("VersionLabel", v.VersionLabel)
	}
	hdr.Set("Content-Type", v.ContentType)
	w.WriteHeader(status)
	_, _ = w.Write(v.Content)
}

func (h *Handler) createVersion(w http.ResponseWriter, r *http.Request) error {
	content, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	in := flags.CreateVersionInput{
		Content: content, ContentType: r.Header.Get("Content-Type"),
		Description: r.Header.Get("Description"), VersionLabel: r.Header.Get("VersionLabel"),
	}
	if latest := r.Header.Get("Latest-Version-Number"); latest != "" {
		n, err := strconv.Atoi(latest)
		if err != nil {
			return badRequest("Latest-Version-Number must be an integer")
		}
		in.LatestVersionNumber = &n
	}
	v, err := h.engine.CreateHostedConfigurationVersion(r.Context(), r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId"), in)
	if err != nil {
		return err
	}
	writeVersion(w, http.StatusCreated, v)
	return nil
}

func (h *Handler) listVersions(_ context.Context, r *http.Request) (int, any, error) {
	max, err := queryInt(r, "max_results")
	if err != nil {
		return 0, nil, err
	}
	q := r.URL.Query()
	page, err := h.engine.ListHostedConfigurationVersions(r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId"),
		q.Get("version_label"), max, q.Get("next_token"))
	if err != nil {
		return 0, nil, err
	}
	out := listOutput[versionSummary]{Items: []versionSummary{}, NextToken: page.NextToken}
	for _, v := range page.Items {
		out.Items = append(out.Items, versionSummary{ApplicationId: v.ApplicationId, ConfigurationProfileId: v.ConfigurationProfileId,
			VersionNumber: v.VersionNumber, Description: v.Description, ContentType: v.ContentType, VersionLabel: v.VersionLabel})
	}
	return http.StatusOK, out, nil
}

func (h *Handler) getVersion(w http.ResponseWriter, r *http.Request) error {
	n, err := pathInt(r, "VersionNumber")
	if err != nil {
		return err
	}
	v, err := h.engine.GetHostedConfigurationVersion(r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId"), n)
	if err != nil {
		return err
	}
	writeVersion(w, http.StatusOK, v)
	return nil
}

func (h *Handler) deleteVersion(ctx context.Context, r *http.Request) (int, any, error) {
	n, err := pathInt(r, "VersionNumber")
	if err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, h.engine.DeleteHostedConfigurationVersion(ctx, r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId"), n)
}

// ---------------------------------------------------------------------------
// Deployment strategies
// ---------------------------------------------------------------------------

type strategyBody struct {
	Name                        string
	Description                 *string
	DeploymentDurationInMinutes *int
	FinalBakeTimeInMinutes      *int
	GrowthFactor                *float64
	GrowthType                  *string
	ReplicateTo                 string
	Tags                        map[string]string
}

func (b strategyBody) input() flags.StrategyInput {
	return flags.StrategyInput{Name: b.Name, Description: b.Description, DeploymentDurationInMinutes: b.DeploymentDurationInMinutes,
		FinalBakeTimeInMinutes: b.FinalBakeTimeInMinutes, GrowthFactor: b.GrowthFactor, GrowthType: b.GrowthType,
		ReplicateTo: b.ReplicateTo, Tags: b.Tags}
}

func (h *Handler) createStrategy(ctx context.Context, r *http.Request) (int, any, error) {
	var in strategyBody
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	s, err := h.engine.CreateDeploymentStrategy(ctx, in.input())
	return http.StatusCreated, s, err
}

func (h *Handler) listStrategies(_ context.Context, r *http.Request) (int, any, error) {
	max, err := queryInt(r, "max_results")
	if err != nil {
		return 0, nil, err
	}
	page, err := h.engine.ListDeploymentStrategies(max, r.URL.Query().Get("next_token"))
	return http.StatusOK, list(page), err
}

func (h *Handler) getStrategy(_ context.Context, r *http.Request) (int, any, error) {
	s, err := h.engine.GetDeploymentStrategy(r.PathValue("DeploymentStrategyId"))
	return http.StatusOK, s, err
}

func (h *Handler) updateStrategy(ctx context.Context, r *http.Request) (int, any, error) {
	var in strategyBody
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	s, err := h.engine.UpdateDeploymentStrategy(ctx, r.PathValue("DeploymentStrategyId"), in.input())
	return http.StatusOK, s, err
}

func (h *Handler) deleteStrategy(ctx context.Context, r *http.Request) (int, any, error) {
	return http.StatusNoContent, nil, h.engine.DeleteDeploymentStrategy(ctx, r.PathValue("DeploymentStrategyId"))
}

// ---------------------------------------------------------------------------
// Deployments
// ---------------------------------------------------------------------------

func (h *Handler) startDeployment(ctx context.Context, r *http.Request) (int, any, error) {
	var in struct {
		DeploymentStrategyId   string
		ConfigurationProfileId string
		ConfigurationVersion   string
		Description            string
		Tags                   map[string]string
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	d, err := h.engine.StartDeployment(ctx, r.PathValue("ApplicationId"), r.PathValue("EnvironmentId"), flags.StartDeploymentInput{
		DeploymentStrategyId: in.DeploymentStrategyId, ConfigurationProfileId: in.ConfigurationProfileId,
		ConfigurationVersion: in.ConfigurationVersion, Description: in.Description, Tags: in.Tags,
	})
	return http.StatusCreated, d, err
}

func (h *Handler) listDeployments(_ context.Context, r *http.Request) (int, any, error) {
	max, err := queryInt(r, "max_results")
	if err != nil {
		return 0, nil, err
	}
	page, err := h.engine.ListDeployments(r.PathValue("ApplicationId"), r.PathValue("EnvironmentId"), max, r.URL.Query().Get("next_token"))
	if err != nil {
		return 0, nil, err
	}
	out := listOutput[deploymentSummary]{Items: []deploymentSummary{}, NextToken: page.NextToken}
	for _, d := range page.Items {
		out.Items = append(out.Items, deploymentSummary{DeploymentNumber: d.DeploymentNumber, ConfigurationName: d.ConfigurationName,
			ConfigurationVersion: d.ConfigurationVersion, DeploymentDurationInMinutes: d.DeploymentDurationInMinutes,
			GrowthType: d.GrowthType, GrowthFactor: d.GrowthFactor, FinalBakeTimeInMinutes: d.FinalBakeTimeInMinutes,
			State: d.State, PercentageComplete: d.PercentageComplete, StartedAt: d.StartedAt, CompletedAt: d.CompletedAt,
			VersionLabel: d.VersionLabel})
	}
	return http.StatusOK, out, nil
}

func (h *Handler) getDeployment(_ context.Context, r *http.Request) (int, any, error) {
	n, err := pathInt(r, "DeploymentNumber")
	if err != nil {
		return 0, nil, err
	}
	d, err := h.engine.GetDeployment(r.PathValue("ApplicationId"), r.PathValue("EnvironmentId"), n)
	return http.StatusOK, d, err
}

func (h *Handler) stopDeployment(ctx context.Context, r *http.Request) (int, any, error) {
	n, err := pathInt(r, "DeploymentNumber")
	if err != nil {
		return 0, nil, err
	}
	allowRevert := strings.EqualFold(r.Header.Get("Allow-Revert"), "true")
	d, err := h.engine.StopDeployment(ctx, r.PathValue("ApplicationId"), r.PathValue("EnvironmentId"), n, allowRevert)
	return http.StatusAccepted, d, err
}

func (h *Handler) getConfiguration(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	cfg, err := h.engine.GetConfiguration(r.PathValue("Application"), r.PathValue("Environment"), r.PathValue("Configuration"),
		q.Get("client_id"), q.Get("client_configuration_version"))
	if err != nil {
		return err
	}
	w.Header().Set("Configuration-Version", cfg.ConfigurationVersion)
	if cfg.ContentType != "" {
		w.Header().Set("Content-Type", cfg.ContentType)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(cfg.Content)
	return nil
}

// ---------------------------------------------------------------------------
// Tags
// ---------------------------------------------------------------------------

func (h *Handler) tagResource(ctx context.Context, r *http.Request) (int, any, error) {
	var in struct{ Tags map[string]string }
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, h.engine.TagResource(ctx, r.PathValue("ResourceArn"), in.Tags)
}

func (h *Handler) untagResource(ctx context.Context, r *http.Request) (int, any, error) {
	keys := r.URL.Query()["tagKeys"]
	if len(keys) == 0 {
		return 0, nil, badRequest("tagKeys is required")
	}
	return http.StatusNoContent, nil, h.engine.UntagResource(ctx, r.PathValue("ResourceArn"), keys)
}

func (h *Handler) listTags(_ context.Context, r *http.Request) (int, any, error) {
	tags, err := h.engine.ListTagsForResource(r.PathValue("ResourceArn"))
	return http.StatusOK, map[string]any{"Tags": tags}, err
}
