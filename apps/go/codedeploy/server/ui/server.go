// Package ui is the OpenCodeDeploy web dashboard, built on the shared openaws
// UI base (pkgs/v1/server/ui): layout, styles, credentials and metrics pages.
//
// Pages talk to the domain engine directly (no wire protocol).
package ui

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"sort"

	"github.com/prometheus/client_golang/prometheus"

	terraform "github.com/tguidoux/openaws/examples/codedeploy/terraform"
	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

//go:embed templates/*.html
var templateFS embed.FS

// base is the service identity rendered by the shared layout.
var base = sharedui.Base{
	ServiceName: "OpenCodeDeploy",
	NavLinks: []sharedui.NavLink{
		{Key: "apps", Href: "/", Text: "Applications"},
		{Key: "configs", Href: "/configs", Text: "Deployment configs"},
	},
}

var templates = parseTemplates()

func parseTemplates() map[string]*template.Template {
	partial := mustRead("templates/partials.html")
	pages := map[string]string{
		"credentials.html": sharedui.CredentialsTemplate(),
		"metrics.html":     sharedui.MetricsTemplate(),
		"terraform.html":   sharedui.TerraformTemplate(),
	}
	entries, err := templateFS.ReadDir("templates")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		if e.Name() == "partials.html" {
			continue
		}
		pages[e.Name()] = mustRead("templates/"+e.Name()) + partial
	}
	return sharedui.ParsePages(pages, funcs)
}

func mustRead(name string) string {
	data, err := templateFS.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return string(data)
}

var funcs = template.FuncMap{
	"fmtTime": func(t *codedeploy.Time) string {
		if t == nil {
			return "—"
		}
		return t.Local().Format("2006-01-02 15:04:05")
	},
	"stateClass": stateClass,
	"json": func(v any) string {
		data, _ := json.MarshalIndent(v, "", "  ")
		return string(data)
	},
	"pathEscape": url.PathEscape,
}

// stateClass maps a deployment, instance or lifecycle-event status to a
// badge CSS class.
func stateClass(state string) string {
	switch state {
	case codedeploy.DeploymentSucceeded:
		return "badge-success"
	case codedeploy.DeploymentFailed:
		return "badge-danger"
	case codedeploy.DeploymentInProgress, codedeploy.DeploymentStopped, codedeploy.DeploymentReady:
		return "badge-warning"
	default:
		return "badge-standard"
	}
}

// Server is the OpenCodeDeploy web dashboard.
type Server = sharedui.Server

// handler serves the dashboard pages.
type handler struct {
	engine         *codedeploy.Engine
	log            logger.LoggerInterface
	endpoint       string
	region         string
	metricsEnabled bool
}

// view is the data passed to every template.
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
	p.CLIEnvVars = h.cliEnv()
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

func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	fe := codedeploy.AsError(err)
	status := http.StatusInternalServerError
	if codedeploy.IsNotFound(fe) || fe.Code == codedeploy.CodeBadRequest {
		status = http.StatusNotFound
	}
	w.WriteHeader(status)
	h.render(w, "error.html", page(r, "Error", "apps"), fe.Message)
}

func (h *handler) cliEnv() string {
	return fmt.Sprintf("export AWS_ENDPOINT_URL=%q\nexport AWS_DEFAULT_REGION=%q\n# + AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY from the Credentials page",
		h.endpoint, h.region)
}

// NewServer creates the UI server on the given port.
func NewServer(port int, engine *codedeploy.Engine, store credentials.CredentialStore, endpointURL, region, accountID string, metricsEnabled bool, log logger.LoggerInterface) *Server {
	h := &handler{engine: engine, log: log, endpoint: endpointURL, region: region, metricsEnabled: metricsEnabled}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", h.index)
	mux.HandleFunc("POST /apps", h.createApp)
	mux.HandleFunc("GET /apps/{app}", h.appPage)
	mux.HandleFunc("POST /apps/{app}/delete", h.deleteApp)
	mux.HandleFunc("POST /apps/{app}/groups", h.createGroup)
	mux.HandleFunc("GET /apps/{app}/groups/{group}", h.groupPage)
	mux.HandleFunc("POST /apps/{app}/groups/{group}/delete", h.deleteGroup)
	mux.HandleFunc("POST /apps/{app}/groups/{group}/deployments", h.createDeployment)
	mux.HandleFunc("GET /apps/{app}/groups/{group}/deployments/{id}", h.deploymentPage)
	mux.HandleFunc("POST /apps/{app}/groups/{group}/deployments/{id}/stop", h.stopDeployment)
	mux.HandleFunc("POST /apps/{app}/groups/{group}/deployments/{id}/approve", h.approveDeployment)
	mux.HandleFunc("GET /configs", h.configsPage)

	sharedui.NewCredentialHandler(store, log, endpointURL, region, accountID,
		func(w http.ResponseWriter, cp *sharedui.CredentialsPage) {
			h.render(w, "credentials.html", cp.Page, cp)
		}).RegisterRoutes(mux)
	sharedui.MetricRoutes(mux, metricsEnabled, prometheus.DefaultGatherer, "opencodedeploy_",
		func(w http.ResponseWriter, mp *sharedui.MetricPage) {
			h.render(w, "metrics.html", mp.Page, mp)
		})
	sharedui.TerraformRoutes(mux, sharedui.TerraformOptions{
		Service: "codedeploy", EndpointURL: endpointURL, Region: region, Example: terraform.MainTF,
	}, func(w http.ResponseWriter, tp *sharedui.TerraformPage) {
		h.render(w, "terraform.html", tp.Page, tp)
	})
	return sharedui.NewServer(port, mux, nil)
}

// ---------------------------------------------------------------------------
// Pages
// ---------------------------------------------------------------------------

type appRow struct {
	App    *codedeploy.Application
	Groups int
}

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	apps, err := h.engine.ListApplications()
	if err != nil {
		h.fail(w, r, err)
		return
	}
	rows := make([]appRow, 0, len(apps))
	for i := range apps {
		groups, err := h.engine.ListDeploymentGroups(apps[i].ApplicationName)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		rows = append(rows, appRow{App: &apps[i], Groups: len(groups)})
	}
	h.render(w, "index.html", page(r, "Applications", "apps"), map[string]any{
		"Apps":     rows,
		"Endpoint": h.endpoint,
	})
}

func (h *handler) createApp(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.fail(w, r, err)
		return
	}
	desc := r.FormValue("description")
	_, err := h.engine.CreateApplication(codedeploy.ApplicationInput{
		ApplicationName: r.FormValue("name"),
		Description:     &desc,
	})
	if err != nil {
		http.Redirect(w, r, "/?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/?success=Application+created", http.StatusSeeOther)
}

type groupRow struct {
	Group       *codedeploy.DeploymentGroup
	Deployments []codedeploy.Deployment
}

func (h *handler) appPage(w http.ResponseWriter, r *http.Request) {
	appName := r.PathValue("app")
	app, err := h.engine.GetApplication(appName)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	groups, err := h.engine.ListDeploymentGroups(appName)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	rows := make([]groupRow, 0, len(groups))
	for i := range groups {
		deployments, err := h.engine.ListDeployments(appName, groups[i].DeploymentGroupName, nil)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		if len(deployments) > 5 {
			deployments = deployments[:5]
		}
		rows = append(rows, groupRow{Group: &groups[i], Deployments: deployments})
	}
	configs, err := h.engine.ListDeploymentConfigs()
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "app.html", page(r, appName, "apps"), map[string]any{
		"App":     app,
		"Groups":  rows,
		"Configs": configs,
	})
}

func (h *handler) deleteApp(w http.ResponseWriter, r *http.Request) {
	if err := h.engine.DeleteApplication(r.PathValue("app")); err != nil {
		http.Redirect(w, r, "/?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/?success=Application+deleted", http.StatusSeeOther)
}

func (h *handler) createGroup(w http.ResponseWriter, r *http.Request) {
	appName := r.PathValue("app")
	if err := r.ParseForm(); err != nil {
		h.fail(w, r, err)
		return
	}
	_, err := h.engine.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName:      appName,
		DeploymentGroupName:  r.FormValue("name"),
		DeploymentConfigName: r.FormValue("deploymentConfigName"),
	})
	if err != nil {
		http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"?success=Deployment+group+created", http.StatusSeeOther)
}

func (h *handler) deleteGroup(w http.ResponseWriter, r *http.Request) {
	appName := r.PathValue("app")
	if err := h.engine.DeleteDeploymentGroup(appName, r.PathValue("group")); err != nil {
		http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"?success=Deployment+group+deleted", http.StatusSeeOther)
}

func (h *handler) createDeployment(w http.ResponseWriter, r *http.Request) {
	appName, groupName := r.PathValue("app"), r.PathValue("group")
	if err := r.ParseForm(); err != nil {
		h.fail(w, r, err)
		return
	}
	rev := &codedeploy.Revision{
		RevisionType:   "AppSpecContent",
		AppSpecContent: &codedeploy.AppSpecContent{Content: r.FormValue("bundle")},
	}
	_, err := h.engine.CreateDeployment(codedeploy.DeploymentInput{
		ApplicationName:     appName,
		DeploymentGroupName: groupName,
		Revision:            rev,
	})
	if err != nil {
		http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"/groups/"+url.PathEscape(groupName)+
			"?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"/groups/"+url.PathEscape(groupName)+
		"?success=Deployment+started", http.StatusSeeOther)
}

func (h *handler) groupPage(w http.ResponseWriter, r *http.Request) {
	appName, groupName := r.PathValue("app"), r.PathValue("group")
	group, err := h.engine.GetDeploymentGroup(appName, groupName)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	deployments, err := h.engine.ListDeployments(appName, groupName, nil)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "group.html", page(r, appName+"/"+groupName, "apps"), map[string]any{
		"App":         appName,
		"Group":       group,
		"Deployments": deployments,
	})
}

func (h *handler) deploymentPage(w http.ResponseWriter, r *http.Request) {
	appName, groupName, id := r.PathValue("app"), r.PathValue("group"), r.PathValue("id")
	d, err := h.engine.GetDeployment(id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	instances, err := h.engine.ListDeploymentInstances(id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	sort.Slice(instances, func(i, j int) bool { return instances[i].InstanceId < instances[j].InstanceId })
	p := page(r, "Deployment "+id, "apps")
	if d.Status == codedeploy.DeploymentInProgress || d.Status == codedeploy.DeploymentReady {
		p.Refresh = 5
	}
	h.render(w, "deployment.html", p, map[string]any{
		"App":        appName,
		"Group":      groupName,
		"Deployment": d,
		"Instances":  instances,
	})
}

func (h *handler) stopDeployment(w http.ResponseWriter, r *http.Request) {
	appName, groupName, id := r.PathValue("app"), r.PathValue("group"), r.PathValue("id")
	if _, err := h.engine.StopDeployment(id); err != nil {
		http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"/groups/"+url.PathEscape(groupName)+
			"/deployments/"+url.PathEscape(id)+"?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"/groups/"+url.PathEscape(groupName)+
		"/deployments/"+url.PathEscape(id)+"?success=Deployment+stopped", http.StatusSeeOther)
}

// approveDeployment continues a deployment waiting for approval (Ready).
func (h *handler) approveDeployment(w http.ResponseWriter, r *http.Request) {
	appName, groupName, id := r.PathValue("app"), r.PathValue("group"), r.PathValue("id")
	page := "/apps/" + url.PathEscape(appName) + "/groups/" + url.PathEscape(groupName) + "/deployments/" + url.PathEscape(id)
	if _, err := h.engine.ContinueDeployment(id, ""); err != nil {
		http.Redirect(w, r, page+"?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, page+"?success=Deployment+approved", http.StatusSeeOther)
}

func (h *handler) configsPage(w http.ResponseWriter, r *http.Request) {
	configs, err := h.engine.ListDeploymentConfigs()
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "configs.html", page(r, "Deployment configs", "configs"), map[string]any{
		"Configs": configs,
	})
}
