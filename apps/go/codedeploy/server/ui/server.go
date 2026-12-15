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
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	terraform "github.com/tguidoux/openaws/examples/codedeploy/terraform"
	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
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
			return sharedui.NoTime
		}
		return sharedui.FormatTime(t.Time)
	},
	"stateClass": stateClass,
	"json": func(v any) string {
		data, _ := json.MarshalIndent(v, "", "  ")
		return string(data)
	},
	"pathEscape":  url.PathEscape,
	"timeLeft":    func(t *codedeploy.Time) string { return timeLeft(t, time.Now()) },
	"readyOption": readyOption,
	"revision":    revisionSummary,
	"nilReady":    func() *codedeploy.DeploymentReadyOption { return nil },
	"requiresApproval": func(o *codedeploy.DeploymentReadyOption) bool {
		return o != nil && o.ActionOnTimeout == codedeploy.ReadyActionStop
	},
	"decision": func(d codedeploy.Deployment, ret string) decisionView {
		return decisionView{D: d, Return: ret}
	},
	"approvalLabel": approvalLabel,
}

func approvalLabel(mode string) string {
	switch mode {
	case codedeploy.ApprovalManual:
		return "Approved manually"
	case codedeploy.ApprovalAutoDeployment:
		return "Auto-approved (deployment)"
	case codedeploy.ApprovalAutoGroup:
		return "Auto-approved (group setting)"
	}
	return mode
}

// revisionSummary is a one-line description of a deployment's revision.
func revisionSummary(rev *codedeploy.Revision) string {
	if rev == nil {
		return "—"
	}
	short := func(s string) string {
		s = strings.Join(strings.Fields(s), " ")
		if r := []rune(s); len(r) > 60 {
			return string(r[:57]) + "…"
		}
		return s
	}
	switch {
	case rev.S3Location != nil:
		return "s3://" + rev.S3Location.Bucket + "/" + rev.S3Location.Key
	case rev.GitHubLocation != nil:
		return rev.GitHubLocation.Repository + "@" + rev.GitHubLocation.CommitId
	case rev.String != nil:
		return short(rev.String.Content)
	case rev.AppSpecContent != nil:
		return short(rev.AppSpecContent.Content)
	}
	return rev.RevisionType
}

// timeLeft is the time before a Ready deployment stops (ReadyUntil): "no
// limit" without a wait, "stopping" once it has passed.
func timeLeft(until *codedeploy.Time, now time.Time) string {
	if until == nil {
		return "no limit"
	}
	d := until.Sub(now)
	switch {
	case d <= 0:
		return "stopping"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// readyOption returns the approval setting of a group (nil: none).
func readyOption(g *codedeploy.DeploymentGroup) *codedeploy.DeploymentReadyOption {
	if g == nil || g.BlueGreenDeploymentConfiguration == nil {
		return nil
	}
	return g.BlueGreenDeploymentConfiguration.DeploymentReadyOption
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
	// iam authorizes the actions the UI takes on behalf of the signed-in
	// principal (approve, reject, auto-approve); nil without OpenIAM.
	iam *iamauth.Enforcement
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
	h.render(w, "error.html", page(r, sharedui.ErrorTitle(status), "apps"), sharedui.ErrorPage{
		Message: fe.Message, NotFound: status == http.StatusNotFound, BackHref: "/", BackText: "Applications",
	})
}

func (h *handler) cliEnv() string {
	return fmt.Sprintf("export AWS_ENDPOINT_URL=%q\nexport AWS_DEFAULT_REGION=%q\n# + AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY from the Credentials page",
		h.endpoint, h.region)
}

// NewServer creates the UI server on the given port. With OpenIAM (iam
// enabled), approving, rejecting and auto-approving deployments are
// authorized for the signed-in principal like the API actions
// (codedeploy:ContinueDeployment, codedeploy:StopDeployment).
func NewServer(port int, engine *codedeploy.Engine, store credentials.CredentialStore, endpointURL, region, accountID string, metricsEnabled bool, iam *iamauth.Enforcement, log logger.LoggerInterface) *Server {
	h := &handler{engine: engine, log: log, endpoint: endpointURL, region: region, metricsEnabled: metricsEnabled, iam: iam}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", h.index)
	mux.HandleFunc("POST /apps", h.createApp)
	mux.HandleFunc("POST /apps/bulk", h.bulkApps)
	mux.HandleFunc("GET /apps/{app}", h.appPage)
	mux.HandleFunc("POST /apps/{app}/delete", h.deleteApp)
	mux.HandleFunc("POST /apps/{app}/groups", h.createGroup)
	mux.HandleFunc("GET /apps/{app}/groups/{group}", h.groupPage)
	mux.HandleFunc("POST /apps/{app}/groups/{group}/delete", h.deleteGroup)
	mux.HandleFunc("POST /apps/{app}/groups/{group}/approval", h.updateGroupApproval)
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
	App     *codedeploy.Application
	Groups  int
	Waiting int
}

// decisionView is the data of the decisionButtons and deploymentStatus
// partials: a deployment and the page to return to.
type decisionView struct {
	D      codedeploy.Deployment
	Return string
}

// approvals are the deployments waiting for approval rendered by the
// "approvals" partial, with the page to return to after a decision.
type approvals struct {
	Deployments []codedeploy.Deployment
	Return      string
	// ShowApp adds the application column (home page).
	ShowApp bool
}

// waitingDeployments lists the deployments waiting for approval, optionally
// of one application or group.
func (h *handler) waitingDeployments(appName, groupName string) ([]codedeploy.Deployment, error) {
	all, err := h.engine.ListDeploymentsAwaitingApproval()
	if err != nil {
		return nil, err
	}
	out := make([]codedeploy.Deployment, 0, len(all))
	for _, d := range all {
		if (appName == "" || d.ApplicationName == appName) && (groupName == "" || d.DeploymentGroupName == groupName) {
			out = append(out, d)
		}
	}
	return out, nil
}

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	apps, err := h.engine.ListApplications()
	if err != nil {
		h.fail(w, r, err)
		return
	}
	waiting, err := h.waitingDeployments("", "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	perApp := map[string]int{}
	for _, d := range waiting {
		perApp[d.ApplicationName]++
	}
	rows := make([]appRow, 0, len(apps))
	for i := range apps {
		groups, err := h.engine.ListDeploymentGroups(apps[i].ApplicationName)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		rows = append(rows, appRow{App: &apps[i], Groups: len(groups), Waiting: perApp[apps[i].ApplicationName]})
	}
	p := page(r, "Applications", "apps")
	if len(waiting) > 0 {
		p.Refresh = 10 // keep the time left current
	}
	list := sharedui.NewList(r, "name", []string{"name", "groups", "waiting"}, len(rows)).
		Columns("name", "Name", "groups", "Deployment groups", "waiting", "Waiting for approval")
	sharedui.SortBy(rows, list.Sort, func(row appRow) sharedui.SortKey {
		switch list.Sort.Key {
		case "groups":
			return sharedui.SortKey{Number: float64(row.Groups), Text: row.App.ApplicationName}
		case "waiting":
			return sharedui.SortKey{Number: float64(row.Waiting), Text: row.App.ApplicationName}
		}
		return sharedui.SortKey{Text: row.App.ApplicationName}
	})
	h.render(w, "index.html", p, map[string]any{
		"Apps":      sharedui.PageSlice(rows, list.List),
		"List":      list,
		"Endpoint":  h.endpoint,
		"Approvals": approvals{Deployments: waiting, Return: "/", ShowApp: true},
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
		http.Redirect(w, r, "/?error="+url.QueryEscape(sharedui.MessageOf(err)), http.StatusSeeOther)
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
	waiting, err := h.waitingDeployments(appName, "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	appPath := "/apps/" + url.PathEscape(appName)
	h.render(w, "app.html", page(r, appName, "apps"), map[string]any{
		"App":       app,
		"Groups":    rows,
		"Configs":   configs,
		"Approvals": approvals{Deployments: waiting, Return: appPath},
		"Return":    appPath,
	})
}

// bulkApps deletes the applications selected on the index page. Every
// selected application is attempted; the ones the engine refuses (an
// application that still has deployment groups) are reported and the others
// are deleted.
func (h *handler) bulkApps(w http.ResponseWriter, r *http.Request) {
	sel, err := sharedui.ParseBulk(r)
	if err != nil {
		http.Redirect(w, r, "/?error="+url.QueryEscape(sharedui.MessageOf(err)), http.StatusSeeOther)
		return
	}
	if sel.Action != "delete" {
		http.Redirect(w, r, "/?error="+url.QueryEscape("Unsupported action "+sel.Action), http.StatusSeeOther)
		return
	}
	done, failed := 0, []string{}
	for _, name := range sel.IDs {
		if err := h.engine.DeleteApplication(name); err != nil {
			failed = append(failed, name+": "+sharedui.MessageOf(err))
			continue
		}
		done++
	}
	msg := fmt.Sprintf("%d applications deleted", done)
	if done == 1 {
		msg = "1 application deleted"
	}
	key := "success"
	if len(failed) > 0 {
		msg = fmt.Sprintf("%s. %d not deleted: %s", msg, len(failed), strings.Join(failed, "; "))
		key = "error"
	}
	http.Redirect(w, r, "/?"+key+"="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (h *handler) deleteApp(w http.ResponseWriter, r *http.Request) {
	if err := h.engine.DeleteApplication(r.PathValue("app")); err != nil {
		http.Redirect(w, r, "/?error="+url.QueryEscape(sharedui.MessageOf(err)), http.StatusSeeOther)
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
	bg, err := approvalFromForm(r)
	if err != nil {
		http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"?error="+url.QueryEscape(sharedui.MessageOf(err)), http.StatusSeeOther)
		return
	}
	_, err = h.engine.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName:                  appName,
		DeploymentGroupName:              r.FormValue("name"),
		DeploymentConfigName:             r.FormValue("deploymentConfigName"),
		BlueGreenDeploymentConfiguration: bg,
	})
	if err != nil {
		http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"?error="+url.QueryEscape(sharedui.MessageOf(err)), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"?success=Deployment+group+created", http.StatusSeeOther)
}

// approvalFromForm reads the approval setting of the group forms: "auto"
// (CONTINUE_DEPLOYMENT) or "require" (STOP_DEPLOYMENT after waitMinutes, 0:
// no limit).
func approvalFromForm(r *http.Request) (*codedeploy.BlueGreenDeploymentConfiguration, error) {
	opt := &codedeploy.DeploymentReadyOption{ActionOnTimeout: codedeploy.ReadyActionContinue}
	switch r.FormValue("approval") {
	case "", "auto":
	case "require":
		opt.ActionOnTimeout = codedeploy.ReadyActionStop
		if v := strings.TrimSpace(r.FormValue("waitMinutes")); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return nil, fmt.Errorf("invalid wait time %q: enter a number of minutes", v)
			}
			opt.WaitTimeInMinutes = n
		}
	default:
		return nil, fmt.Errorf("invalid approval setting %q", r.FormValue("approval"))
	}
	return &codedeploy.BlueGreenDeploymentConfiguration{DeploymentReadyOption: opt}, nil
}

// updateGroupApproval changes the approval setting of a group (console edit
// form): require approval with a wait, or auto-approve.
func (h *handler) updateGroupApproval(w http.ResponseWriter, r *http.Request) {
	appName, groupName := r.PathValue("app"), r.PathValue("group")
	groupPath := "/apps/" + url.PathEscape(appName) + "/groups/" + url.PathEscape(groupName)
	if err := r.ParseForm(); err != nil {
		h.fail(w, r, err)
		return
	}
	bg, err := approvalFromForm(r)
	if err == nil {
		_, err = h.engine.UpdateDeploymentGroup(appName, groupName, &codedeploy.GroupInput{BlueGreenDeploymentConfiguration: bg})
	}
	if err != nil {
		http.Redirect(w, r, groupPath+"?error="+url.QueryEscape(sharedui.MessageOf(err)), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, groupPath+"?success=Approval+setting+saved", http.StatusSeeOther)
}

func (h *handler) deleteGroup(w http.ResponseWriter, r *http.Request) {
	appName := r.PathValue("app")
	if err := h.engine.DeleteDeploymentGroup(appName, r.PathValue("group")); err != nil {
		http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"?error="+url.QueryEscape(sharedui.MessageOf(err)), http.StatusSeeOther)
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
	autoApprove := r.FormValue("autoApprove") != ""
	var err error
	if autoApprove {
		// Like the API: auto-approving requires the approval permission.
		err = h.authorize(r, appName, groupName, "ContinueDeployment")
	}
	if err == nil {
		_, err = h.engine.CreateDeployment(codedeploy.DeploymentInput{
			ApplicationName:     appName,
			DeploymentGroupName: groupName,
			Revision:            rev,
			AutoApprove:         autoApprove,
			Caller:              principalName(r),
		})
	}
	if err != nil {
		http.Redirect(w, r, "/apps/"+url.PathEscape(appName)+"/groups/"+url.PathEscape(groupName)+
			"?error="+url.QueryEscape(sharedui.MessageOf(err)), http.StatusSeeOther)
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
		"Return":      "/apps/" + url.PathEscape(appName) + "/groups/" + url.PathEscape(groupName),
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
		"History":    DeploymentHistory(d),
	})
}

// DeploymentHistory is the timeline of a deployment, built from the times the
// engine records: created, started (after approval when the group requires
// one) and completed, newest first. Steps that have not happened are left out.
func DeploymentHistory(d *codedeploy.Deployment) []sharedui.HistoryEntry {
	var out []sharedui.HistoryEntry
	if d.CompleteTime != nil {
		e := sharedui.HistoryEntry{Time: d.CompleteTime.Time, Title: d.Status, Tone: deploymentTone(d.Status), Detail: d.StatusReason}
		if d.ErrorInformation != nil {
			e.Detail = strings.TrimSpace(d.ErrorInformation.Code + ": " + d.ErrorInformation.Message)
		}
		out = append(out, e)
	}
	if d.StartTime != nil {
		e := sharedui.HistoryEntry{Time: d.StartTime.Time, Title: "Started", Tone: "info"}
		if d.ApprovalMode != "" {
			e.Detail = approvalLabel(d.ApprovalMode)
			e.Actor = d.ApprovedBy
		}
		out = append(out, e)
	}
	if d.CreateTime != nil {
		e := sharedui.HistoryEntry{Time: d.CreateTime.Time, Title: "Created", Actor: d.CreatedBy}
		if e.Actor == "" {
			e.Actor = d.Creator
		}
		if d.Description != "" {
			e.Detail = d.Description
		}
		out = append(out, e)
	}
	return out
}

func deploymentTone(status string) string {
	switch status {
	case codedeploy.DeploymentSucceeded:
		return "ok"
	case codedeploy.DeploymentFailed:
		return "danger"
	case codedeploy.DeploymentStopped:
		return "warning"
	}
	return ""
}

// stopDeployment stops an in-progress deployment or rejects one waiting for
// approval (codedeploy:StopDeployment on the deployment's group).
func (h *handler) stopDeployment(w http.ResponseWriter, r *http.Request) {
	msg := "Deployment stopped"
	h.decide(w, r, "StopDeployment", func(d *codedeploy.Deployment) error {
		if d.Status == codedeploy.DeploymentReady {
			msg = "Deployment " + d.DeploymentId + " rejected"
		}
		_, err := h.engine.StopDeployment(d.DeploymentId)
		return err
	}, &msg)
}

// approveDeployment continues a deployment waiting for approval (Ready),
// recording the signed-in principal as approver
// (codedeploy:ContinueDeployment on the deployment's group).
func (h *handler) approveDeployment(w http.ResponseWriter, r *http.Request) {
	msg := "Deployment approved"
	h.decide(w, r, "ContinueDeployment", func(d *codedeploy.Deployment) error {
		msg = "Deployment " + d.DeploymentId + " approved"
		_, err := h.engine.ContinueDeployment(d.DeploymentId, "", principalName(r))
		return err
	}, &msg)
}

// decide runs an approve/stop decision on the deployment of the path after
// authorizing action on the group the deployment really belongs to, then
// redirects to the page named by the "return" form field (default: the
// deployment page) with the result.
func (h *handler) decide(w http.ResponseWriter, r *http.Request, action string, run func(*codedeploy.Deployment) error, success *string) {
	appName, groupName, id := r.PathValue("app"), r.PathValue("group"), r.PathValue("id")
	back := "/apps/" + url.PathEscape(appName) + "/groups/" + url.PathEscape(groupName) + "/deployments/" + url.PathEscape(id)
	if err := r.ParseForm(); err == nil {
		if ret := r.PostFormValue("return"); safeReturn(ret) {
			back = ret
		}
	}
	err := func() error {
		d, err := h.engine.GetDeployment(id)
		if err != nil {
			return err
		}
		if err := h.authorize(r, d.ApplicationName, d.DeploymentGroupName, action); err != nil {
			return err
		}
		return run(d)
	}()
	if err != nil {
		http.Redirect(w, r, withQuery(back, "error", sharedui.MessageOf(err)), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, withQuery(back, "success", *success), http.StatusSeeOther)
}

// authorize checks codedeploy:<action> on a group for the signed-in
// principal (no-op without OpenIAM).
func (h *handler) authorize(r *http.Request, appName, groupName, action string) error {
	if !h.iam.Enabled() {
		return nil
	}
	arn := h.engine.GroupArn(appName, groupName)
	res := iamauth.Resource{ARN: arn}
	if tags, err := h.engine.ListTagsForResource(arn); err == nil && len(tags) > 0 {
		res.Tags = tags
	}
	if err := h.iam.AuthorizeUI(r, h.region, "codedeploy", action, []iamauth.Resource{res}); err != nil {
		h.log.Warningf("UI %s denied on %s: %v", action, arn, err)
		return err
	}
	return nil
}

// principalName is the signed-in UI principal ("" when the UI is open).
func principalName(r *http.Request) string {
	if p, ok := sharedui.PrincipalFromContext(r.Context()); ok {
		return p.Name
	}
	return ""
}

// safeReturn accepts only local paths of this UI as redirect targets.
func safeReturn(path string) bool {
	return strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") && !strings.ContainsAny(path, "\\\r\n")
}

func withQuery(path, key, value string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + key + "=" + url.QueryEscape(value)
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
