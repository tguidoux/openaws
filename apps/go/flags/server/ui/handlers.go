package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/flags"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

type handler struct {
	engine         *flags.Engine
	log            logger.LoggerInterface
	endpoint       string
	region         string
	metricsEnabled bool
}

// view is the data passed to every service template: the shared page plus
// page-specific data. Embedded shared page types are used by the shared
// credentials and metrics templates.
type view struct {
	*sharedui.Page
	*sharedui.CredentialsPage
	*sharedui.MetricPage
	*sharedui.TerraformPage
	V any
}

func (h *handler) render(w http.ResponseWriter, name string, p *sharedui.Page, data any) {
	p.Base = base
	p.MetricsEnabled = h.metricsEnabled
	v := &view{Page: p, V: data}
	switch d := data.(type) {
	case *sharedui.CredentialsPage:
		v.CredentialsPage = d
	case *sharedui.MetricPage:
		v.MetricPage = d
	case *sharedui.TerraformPage:
		v.TerraformPage = d
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates[name].ExecuteTemplate(w, "layout", v); err != nil {
		h.log.Errorf("template execution failed for %s: %v", name, err)
	}
}

func page(r *http.Request, title, nav string) *sharedui.Page {
	return &sharedui.Page{Title: title, Nav: nav, Error: r.URL.Query().Get("error"), Success: r.URL.Query().Get("success")}
}

func uiCtx(r *http.Request) context.Context { return flags.WithActor(r.Context(), "ui") }

func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	fe := flags.AsError(err)
	status := http.StatusInternalServerError
	switch fe.Code {
	case flags.CodeNotFound:
		status = http.StatusNotFound
	case flags.CodeBadRequest, flags.CodeConflict:
		status = http.StatusBadRequest
	}
	w.WriteHeader(status)
	h.render(w, "error.html", page(r, sharedui.ErrorTitle(status), "apps"), sharedui.ErrorPage{
		Message: fe.Message, NotFound: status == http.StatusNotFound, BackHref: "/", BackText: "Applications",
	})
}

func (h *handler) cliEnv() string {
	return fmt.Sprintf("export AWS_ENDPOINT_URL=%q\nexport AWS_DEFAULT_REGION=%q\n# + AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY from the Credentials page",
		h.endpoint, h.region)
}

// ---------------------------------------------------------------------------
// Applications
// ---------------------------------------------------------------------------

type appRow struct {
	App          flags.Application
	Environments int
	Profiles     int
}

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	// The page lists every application (the engine pages by token): a list
	// cut at the first page would hide the rest.
	var apps flags.Page[flags.Application]
	for tok := ""; ; {
		page, err := h.engine.ListApplications(100, tok)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		apps.Items = append(apps.Items, page.Items...)
		if page.NextToken == "" {
			break
		}
		tok = page.NextToken
	}
	var rows []appRow
	for _, a := range apps.Items {
		row := appRow{App: a}
		if envs, err := h.engine.ListEnvironments(a.Id, 50, ""); err == nil {
			row.Environments = len(envs.Items)
		}
		if ps, err := h.engine.ListConfigurationProfiles(a.Id, "", 50, ""); err == nil {
			row.Profiles = len(ps.Items)
		}
		rows = append(rows, row)
	}
	list := sharedui.NewList(r, "name", []string{"name", "environments", "profiles"}, len(rows)).
		Columns("name", "Name", "environments", "Environments", "profiles", "Profiles")
	sharedui.SortBy(rows, list.Sort, func(row appRow) sharedui.SortKey {
		switch list.Sort.Key {
		case "environments":
			return sharedui.SortKey{Number: float64(row.Environments), Text: row.App.Name}
		case "profiles":
			return sharedui.SortKey{Number: float64(row.Profiles), Text: row.App.Name}
		}
		return sharedui.SortKey{Text: row.App.Name}
	})
	p := page(r, "Applications", "apps")
	p.CLIEnvVars = h.cliEnv()
	h.render(w, "index.html", p, map[string]any{"Apps": sharedui.PageSlice(rows, list.List), "List": list, "Endpoint": h.endpoint})
}

func (h *handler) createApp(w http.ResponseWriter, r *http.Request) {
	app, err := h.engine.CreateApplication(uiCtx(r), strings.TrimSpace(r.FormValue("name")), r.FormValue("description"), nil)
	if err != nil {
		redirect(w, r, "/", "", err)
		return
	}
	if r.FormValue("withDefaults") == "on" {
		for _, env := range []string{"dev", "prod"} {
			if _, err := h.engine.CreateEnvironment(uiCtx(r), app.Id, env, "", nil, nil); err != nil {
				redirect(w, r, "/apps/"+app.Id, "", err)
				return
			}
		}
		if _, err := h.engine.CreateConfigurationProfile(uiCtx(r), app.Id, flags.CreateProfileInput{
			Name: "flags", LocationUri: flags.LocationHosted, Type: schema.ProfileTypeFeatureFlags,
		}); err != nil {
			redirect(w, r, "/apps/"+app.Id, "", err)
			return
		}
	}
	redirect(w, r, "/apps/"+app.Id, "Application created", nil)
}

func (h *handler) appPage(w http.ResponseWriter, r *http.Request) {
	app, err := h.engine.GetApplication(r.PathValue("app"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	envs, err := h.engine.ListEnvironments(app.Id, 50, "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	profiles, err := h.engine.ListConfigurationProfiles(app.Id, "", 50, "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p := page(r, app.Name, "apps")
	h.render(w, "app.html", p, map[string]any{
		"App": app, "Environments": envs.Items, "Profiles": profiles.Items, "Arn": h.engine.ApplicationArn(app.Id),
		"History": h.history(flags.AuditFilter{ApplicationId: app.Id}),
	})
}

func (h *handler) deleteApp(w http.ResponseWriter, r *http.Request) {
	if err := h.engine.DeleteApplication(uiCtx(r), r.PathValue("app")); err != nil {
		redirect(w, r, "/apps/"+r.PathValue("app"), "", err)
		return
	}
	redirect(w, r, "/", "Application deleted", nil)
}

// bulkDelete deletes the items selected on a list page (applications,
// deployment strategies or the SDK keys of an application). Every selected
// item is attempted; the ones the engine refuses (an application that still
// has environments, a predefined strategy, ...) are reported and the others
// are deleted.
func (h *handler) bulkDelete(w http.ResponseWriter, r *http.Request) {
	// The routes are "POST /<apps|strategies>/bulk" and
	// "POST /apps/{app}/sdkkeys/bulk": the kind is the segment before "bulk".
	segments := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	kind := segments[len(segments)-2]
	back := "/" + kind
	if kind == "sdkkeys" {
		back = "/apps/" + r.PathValue("app") + "/sdkkeys"
	}
	sel, err := sharedui.ParseBulk(r)
	if err != nil {
		redirect(w, r, back, "", err)
		return
	}
	if sel.Action != "delete" {
		redirect(w, r, back, "", fmt.Errorf("unknown action %q", sel.Action))
		return
	}
	done, failed := 0, []string{}
	for _, id := range sel.IDs {
		var err error
		switch kind {
		case "apps":
			err = h.engine.DeleteApplication(uiCtx(r), id)
		case "strategies":
			err = h.engine.DeleteDeploymentStrategy(uiCtx(r), id)
		case "sdkkeys":
			err = h.engine.DeleteSDKKey(uiCtx(r), r.PathValue("app"), id)
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			failed = append(failed, id+": "+flags.AsError(err).Message)
			continue
		}
		done++
	}
	msg := fmt.Sprintf("%d %s deleted", done, bulkNoun(kind, done))
	if len(failed) > 0 {
		redirect(w, r, back, "", fmt.Errorf("%s. %d not deleted: %s", msg, len(failed), strings.Join(failed, "; ")))
		return
	}
	redirect(w, r, back, msg, nil)
}

func bulkNoun(kind string, n int) string {
	switch kind {
	case "apps":
		if n == 1 {
			return "application"
		}
		return "applications"
	case "strategies":
		if n == 1 {
			return "deployment strategy"
		}
		return "deployment strategies"
	default:
		if n == 1 {
			return "SDK key"
		}
		return "SDK keys"
	}
}

func (h *handler) createEnv(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("app")
	_, err := h.engine.CreateEnvironment(uiCtx(r), appID, strings.TrimSpace(r.FormValue("name")), r.FormValue("description"), nil, nil)
	redirect(w, r, "/apps/"+appID, "Environment created", err)
}

func (h *handler) deleteEnv(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("app")
	err := h.engine.DeleteEnvironment(uiCtx(r), appID, r.PathValue("env"))
	redirect(w, r, "/apps/"+appID, "Environment deleted", err)
}

func (h *handler) createProfile(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("app")
	in := flags.CreateProfileInput{Name: strings.TrimSpace(r.FormValue("name")), Description: r.FormValue("description"),
		LocationUri: flags.LocationHosted, Type: r.FormValue("type")}
	if s := strings.TrimSpace(r.FormValue("jsonSchema")); s != "" {
		in.Validators = []flags.Validator{{Type: "JSON_SCHEMA", Content: s}}
	}
	p, err := h.engine.CreateConfigurationProfile(uiCtx(r), appID, in)
	if err != nil {
		redirect(w, r, "/apps/"+appID, "", err)
		return
	}
	redirect(w, r, "/apps/"+appID+"/profiles/"+p.Id, "Configuration profile created", nil)
}

func (h *handler) deleteProfile(w http.ResponseWriter, r *http.Request) {
	appID, profileID := r.PathValue("app"), r.PathValue("profile")
	if r.FormValue("withVersions") == "on" {
		versions, err := h.engine.ListHostedConfigurationVersions(appID, profileID, "", 50, "")
		for err == nil {
			for _, v := range versions.Items {
				if err = h.engine.DeleteHostedConfigurationVersion(uiCtx(r), appID, profileID, v.VersionNumber); err != nil {
					break
				}
			}
			if err != nil || versions.NextToken == "" {
				break
			}
			versions, err = h.engine.ListHostedConfigurationVersions(appID, profileID, "", 50, "")
		}
		if err != nil {
			redirect(w, r, "/apps/"+appID+"/profiles/"+profileID, "", err)
			return
		}
	}
	if err := h.engine.DeleteConfigurationProfile(uiCtx(r), appID, profileID); err != nil {
		redirect(w, r, "/apps/"+appID+"/profiles/"+profileID, "", err)
		return
	}
	redirect(w, r, "/apps/"+appID, "Configuration profile deleted", nil)
}

// ---------------------------------------------------------------------------
// Profile page: flag list with per-environment toggles
// ---------------------------------------------------------------------------

// envStatus is the deployed state of the profile in one environment.
type envStatus struct {
	Env    flags.Environment
	State  *flags.DeployedState
	Latest int
	// OutOfDate is true when the latest version is not deployed.
	OutOfDate bool
}

// flagRow is one row of the flag table.
type flagRow struct {
	Key        string
	Def        schema.FlagDefinition
	Default    bool
	PerEnv     []flagEnvCell
	Rules      int
	Deprecated bool
}

type flagEnvCell struct {
	Env     flags.Environment
	Enabled bool
	// Overridden is true when the environment has its own default.
	Overridden bool
}

func (h *handler) profileData(appID, profileID string) (map[string]any, error) {
	app, err := h.engine.GetApplication(appID)
	if err != nil {
		return nil, err
	}
	profile, err := h.engine.GetConfigurationProfile(appID, profileID)
	if err != nil {
		return nil, err
	}
	envs, err := h.engine.ListEnvironments(appID, 50, "")
	if err != nil {
		return nil, err
	}
	latest, err := h.engine.LatestHostedConfigurationVersion(appID, profileID)
	if err != nil {
		return nil, err
	}
	latestNumber := 0
	if latest != nil {
		latestNumber = latest.VersionNumber
	}
	var statuses []envStatus
	for _, env := range envs.Items {
		st, err := h.engine.GetDeployedState(appID, env.Id, profileID)
		if err != nil {
			return nil, err
		}
		statuses = append(statuses, envStatus{Env: env, State: st, Latest: latestNumber,
			OutOfDate: latestNumber > 0 && st.StableVersion != latestNumber && st.TargetVersion != latestNumber})
	}
	strategies, err := h.engine.ListDeploymentStrategies(50, "")
	if err != nil {
		return nil, err
	}
	data := map[string]any{
		"App": app, "Profile": profile, "Environments": envs.Items, "Statuses": statuses,
		"Latest": latest, "Strategies": strategies.Items, "Endpoint": h.endpoint,
		"IsFlags": profile.Type == schema.ProfileTypeFeatureFlags,
	}
	if profile.Type != schema.ProfileTypeFeatureFlags {
		content, contentType := "", "application/json"
		if latest != nil {
			content, contentType = string(latest.Content), latest.ContentType
		}
		data["Content"], data["ContentType"] = content, contentType
		return data, nil
	}
	doc, err := h.engine.GetFlagDocument(appID, profileID)
	if err != nil {
		return nil, err
	}
	var rows []flagRow
	for _, key := range doc.Document.SortedFlagKeys() {
		def := doc.Document.Flags[key]
		row := flagRow{Key: key, Def: def, Default: doc.Document.Values[key]["enabled"] == true,
			Deprecated: def.Deprecation != nil}
		if def.OpenFlags != nil {
			row.Rules = len(def.OpenFlags.Rules)
		}
		for _, env := range envs.Items {
			v := doc.Document.DefaultValue(key, schema.Environment{ID: env.Id, Name: env.Name})
			cell := flagEnvCell{Env: env, Enabled: v["enabled"] == true}
			if def.OpenFlags != nil {
				_, byName := def.OpenFlags.Defaults[env.Name]
				_, byID := def.OpenFlags.Defaults[env.Id]
				cell.Overridden = byName || byID
			}
			row.PerEnv = append(row.PerEnv, cell)
		}
		rows = append(rows, row)
	}
	data["Flags"] = rows
	return data, nil
}

func (h *handler) profilePage(w http.ResponseWriter, r *http.Request) {
	data, err := h.profileData(r.PathValue("app"), r.PathValue("profile"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	profile := data["Profile"].(*flags.ConfigurationProfile)
	data["History"] = h.history(flags.AuditFilter{ApplicationId: profile.ApplicationId, ResourceID: profile.Id})
	h.render(w, "profile.html", page(r, profile.Name, "apps"), data)
}

func (h *handler) profilePath(r *http.Request) string {
	return "/apps/" + r.PathValue("app") + "/profiles/" + r.PathValue("profile")
}

func (h *handler) flagPath(r *http.Request) string {
	return h.profilePath(r) + "/flags/" + r.PathValue("flag")
}

func (h *handler) createFlag(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.FormValue("key"))
	doc, err := h.engine.GetFlagDocument(r.PathValue("app"), r.PathValue("profile"))
	if err == nil {
		if _, exists := doc.Document.Flags[key]; exists {
			err = fmt.Errorf("flag %q already exists", key)
		}
	}
	if err == nil {
		_, err = h.engine.PutFlag(uiCtx(r), r.PathValue("app"), r.PathValue("profile"), key,
			schema.FlagDefinition{Name: r.FormValue("name"), Description: r.FormValue("description")},
			schema.FlagValue{"enabled": r.FormValue("enabled") == "on"})
	}
	if err != nil {
		redirect(w, r, h.profilePath(r), "", err)
		return
	}
	redirect(w, r, h.profilePath(r)+"/flags/"+key, "Flag created (not deployed yet)", nil)
}

// publish deploys a version to one or all environments.
func (h *handler) publish(w http.ResponseWriter, r *http.Request) {
	appID, profileID := r.PathValue("app"), r.PathValue("profile")
	version, _ := strconv.Atoi(r.FormValue("version"))
	strategy := r.FormValue("strategy")
	envIDs := r.Form["env"]
	if len(envIDs) == 0 {
		redirect(w, r, h.profilePath(r), "", fmt.Errorf("select at least one environment"))
		return
	}
	var deployed []string
	for _, envID := range envIDs {
		d, err := h.engine.Publish(uiCtx(r), appID, envID, profileID, version, strategy, r.FormValue("description"))
		if err != nil {
			redirect(w, r, h.profilePath(r), "", err)
			return
		}
		deployed = append(deployed, fmt.Sprintf("#%d", d.DeploymentNumber))
	}
	back := r.FormValue("back")
	if back == "" || !strings.HasPrefix(back, "/") || strings.HasPrefix(back, "//") {
		back = h.profilePath(r)
	}
	redirect(w, r, back, "Deployment "+strings.Join(deployed, ", ")+" started", nil)
}

func (h *handler) saveFreeform(w http.ResponseWriter, r *http.Request) {
	_, err := h.engine.CreateHostedConfigurationVersion(uiCtx(r), r.PathValue("app"), r.PathValue("profile"), flags.CreateVersionInput{
		Content: []byte(r.FormValue("content")), ContentType: r.FormValue("contentType"),
		Description: r.FormValue("description"), VersionLabel: r.FormValue("versionLabel"),
	})
	redirect(w, r, h.profilePath(r), "New version saved (not deployed yet)", err)
}

// ---------------------------------------------------------------------------
// Versions and diffs
// ---------------------------------------------------------------------------

func (h *handler) versionsPage(w http.ResponseWriter, r *http.Request) {
	appID, profileID := r.PathValue("app"), r.PathValue("profile")
	app, err := h.engine.GetApplication(appID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	profile, err := h.engine.GetConfigurationProfile(appID, profileID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var versions []flags.HostedConfigurationVersion
	token := ""
	for {
		page, err := h.engine.ListHostedConfigurationVersions(appID, profileID, "", 50, token)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		versions = append(versions, page.Items...)
		if page.NextToken == "" || len(versions) >= 500 {
			break
		}
		token = page.NextToken
	}
	data := map[string]any{"App": app, "Profile": profile, "Versions": versions}
	to, _ := strconv.Atoi(r.URL.Query().Get("to"))
	if to == 0 && len(versions) > 0 {
		to = versions[0].VersionNumber
	}
	from, err := strconv.Atoi(r.URL.Query().Get("from"))
	if err != nil {
		from = to - 1
		if len(versions) > 1 {
			from = versions[1].VersionNumber
		} else {
			from = 0
		}
	}
	if to > 0 {
		diff, err := h.engine.DiffVersions(appID, profileID, from, to)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		data["Diff"] = diff
		if v, err := h.engine.GetHostedConfigurationVersion(appID, profileID, to); err == nil {
			data["Content"] = schema.PrettyJSON(v.Content)
		}
	}
	h.render(w, "versions.html", page(r, profile.Name+" versions", "apps"), data)
}

// ---------------------------------------------------------------------------
// Environment page: deployments
// ---------------------------------------------------------------------------

func (h *handler) envPage(w http.ResponseWriter, r *http.Request) {
	appID, envID := r.PathValue("app"), r.PathValue("env")
	app, err := h.engine.GetApplication(appID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	env, err := h.engine.GetEnvironment(appID, envID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	deployments, err := h.engine.ListDeployments(appID, envID, 50, "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p := page(r, env.Name, "apps")
	if env.State == flags.EnvDeploying {
		p.Refresh = 5
	}
	h.render(w, "environment.html", p, map[string]any{"App": app, "Env": env, "Deployments": deployments.Items,
		"History": h.history(flags.AuditFilter{ApplicationId: appID, ResourceID: envID})})
}

func (h *handler) stopDeployment(w http.ResponseWriter, r *http.Request) {
	appID, envID := r.PathValue("app"), r.PathValue("env")
	n, _ := strconv.Atoi(r.PathValue("n"))
	_, err := h.engine.StopDeployment(uiCtx(r), appID, envID, n, r.FormValue("revert") == "true")
	redirect(w, r, "/apps/"+appID+"/environments/"+envID, "Deployment stopped", err)
}

func (h *handler) apiDeployments(w http.ResponseWriter, r *http.Request) {
	page, err := h.engine.ListDeployments(r.PathValue("app"), r.PathValue("env"), 20, "")
	if err != nil {
		http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		return
	}
	sharedui.WriteJSON(w, page.Items)
}

// ---------------------------------------------------------------------------
// Strategies and audit
// ---------------------------------------------------------------------------

func (h *handler) strategiesPage(w http.ResponseWriter, r *http.Request) {
	page2, err := h.engine.ListDeploymentStrategies(50, "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "strategies.html", page(r, "Deployment strategies", "strategies"), map[string]any{"Strategies": page2.Items})
}

func (h *handler) createStrategy(w http.ResponseWriter, r *http.Request) {
	duration, err1 := strconv.Atoi(r.FormValue("duration"))
	bake, err2 := strconv.Atoi(r.FormValue("bake"))
	growth, err3 := strconv.ParseFloat(r.FormValue("growth"), 64)
	if err1 != nil || err2 != nil || err3 != nil {
		redirect(w, r, "/strategies", "", fmt.Errorf("duration, bake time and growth factor must be numbers"))
		return
	}
	growthType := r.FormValue("growthType")
	desc := r.FormValue("description")
	_, err := h.engine.CreateDeploymentStrategy(uiCtx(r), flags.StrategyInput{
		Name: strings.TrimSpace(r.FormValue("name")), Description: &desc, DeploymentDurationInMinutes: &duration,
		FinalBakeTimeInMinutes: &bake, GrowthFactor: &growth, GrowthType: &growthType,
	})
	redirect(w, r, "/strategies", "Deployment strategy created", err)
}

func (h *handler) deleteStrategy(w http.ResponseWriter, r *http.Request) {
	err := h.engine.DeleteDeploymentStrategy(uiCtx(r), r.PathValue("id"))
	redirect(w, r, "/strategies", "Deployment strategy deleted", err)
}

func (h *handler) auditPage(w http.ResponseWriter, r *http.Request) {
	appFilter := r.URL.Query().Get("application")
	events, err := h.engine.ListAudit(flags.AuditFilter{ApplicationId: appFilter, Limit: 200})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	apps, _ := h.engine.ListApplications(50, "")
	names := map[string]string{}
	for _, a := range apps.Items {
		names[a.Id] = a.Name
	}
	h.render(w, "audit.html", page(r, "Audit log", "audit"), map[string]any{
		"Events": events, "Apps": apps.Items, "AppNames": names, "Filter": appFilter,
	})
}

// ---------------------------------------------------------------------------
// SDK keys
// ---------------------------------------------------------------------------

func (h *handler) sdkKeysData(appID string) (map[string]any, error) {
	app, err := h.engine.GetApplication(appID)
	if err != nil {
		return nil, err
	}
	keys, err := h.engine.ListSDKKeys(appID)
	if err != nil {
		return nil, err
	}
	envs, err := h.engine.ListEnvironments(appID, 50, "")
	if err != nil {
		return nil, err
	}
	profiles, err := h.engine.ListConfigurationProfiles(appID, schema.ProfileTypeFeatureFlags, 50, "")
	if err != nil {
		return nil, err
	}
	envNames, profileNames := map[string]string{}, map[string]string{}
	for _, e := range envs.Items {
		envNames[e.Id] = e.Name
	}
	for _, p := range profiles.Items {
		profileNames[p.Id] = p.Name
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].CreatedAt.Before(keys[j].CreatedAt.Time) })
	return map[string]any{"App": app, "Keys": keys, "Environments": envs.Items, "Profiles": profiles.Items,
		"EnvNames": envNames, "ProfileNames": profileNames, "Endpoint": h.endpoint}, nil
}

func (h *handler) sdkKeysPage(w http.ResponseWriter, r *http.Request) {
	data, err := h.sdkKeysData(r.PathValue("app"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "sdkkeys.html", page(r, "SDK keys", "apps"), data)
}

func (h *handler) createSDKKey(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("app")
	_, plain, err := h.engine.CreateSDKKey(uiCtx(r), appID, r.FormValue("env"), r.FormValue("profile"), r.FormValue("description"))
	if err != nil {
		redirect(w, r, "/apps/"+appID+"/sdkkeys", "", err)
		return
	}
	data, err := h.sdkKeysData(appID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data["Created"] = plain
	p := page(r, "SDK keys", "apps")
	p.Success = "SDK key created. Copy it now — it won't be shown again."
	h.render(w, "sdkkeys.html", p, data)
}

func (h *handler) deleteSDKKey(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("app")
	err := h.engine.DeleteSDKKey(uiCtx(r), appID, r.PathValue("id"))
	redirect(w, r, "/apps/"+appID+"/sdkkeys", "SDK key revoked", err)
}

// parseJSONField decodes an optional JSON form field.
func parseJSONField(r *http.Request, name string, out any) error {
	raw := strings.TrimSpace(r.FormValue(name))
	if raw == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		return fmt.Errorf("%s is not valid JSON: %v", name, err)
	}
	return nil
}

// historyLimit is how many audit events a detail page shows; the audit log
// page has the rest.
const historyLimit = 10

// history is the shared History timeline of a detail page, read from the
// audit log: the latest changes of the application (or of one of its
// resources), with a link to the filtered audit log.
func (h *handler) history(f flags.AuditFilter) sharedui.History {
	f.Limit = historyLimit
	events, err := h.engine.ListAudit(f)
	empty := "No change recorded yet. Changes made through the API or this UI appear here."
	if err != nil {
		empty = "The audit log could not be read: " + err.Error()
	}
	more := "/audit"
	if f.ApplicationId != "" {
		more += "?application=" + url.QueryEscape(f.ApplicationId)
	}
	return sharedui.NewHistoryMore(AuditHistoryEntries(events), empty, more, "Open the audit log")
}

// AuditHistoryEntries turns audit events into timeline entries: deletions in
// red, stopped deployments in amber, everything else neutral.
func AuditHistoryEntries(events []flags.AuditEvent) []sharedui.HistoryEntry {
	out := make([]sharedui.HistoryEntry, 0, len(events))
	for _, ev := range events {
		e := sharedui.HistoryEntry{Title: sentence(ev.Summary), Detail: ev.Details, Actor: ev.Actor, Source: ev.Action}
		if ev.Time != nil {
			e.Time = ev.Time.Time
		}
		switch {
		case strings.HasPrefix(ev.Action, "Delete"):
			e.Tone = "danger"
		case strings.HasPrefix(ev.Action, "Stop"):
			e.Tone = "warning"
		}
		out = append(out, e)
	}
	return out
}

// sentence capitalises the first letter of an audit summary ("created
// version 3" → "Created version 3").
func sentence(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
