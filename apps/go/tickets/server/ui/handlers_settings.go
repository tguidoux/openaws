package ui

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

type settingsView struct {
	Webhooks []*tickets.Webhook
	// CreatedWebhook is shown once with its secret.
	CreatedWebhook *tickets.Webhook
}

func (h *handler) settings(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "settings")
	if app == nil {
		return
	}
	v := &settingsView{}
	if hooks, err := h.engine.ListWebhooks(h.ctx(r), &tickets.ListWebhooksInput{WorkspaceId: app.Workspace.WorkspaceId, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}}); err == nil {
		v.Webhooks = hooks.Webhooks
	}
	h.render(w, "settings.html", newPage(r, "Settings", "", app, v))
}

func (h *handler) updateWorkspace(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "settings")
	if app == nil {
		return
	}
	_ = r.ParseForm()
	out, err := h.engine.UpdateWorkspace(h.ctx(r), &tickets.UpdateWorkspaceInput{
		WorkspaceId: app.Workspace.WorkspaceId, Name: formOpt(r, "Name"), UrlKey: formOpt(r, "UrlKey"), Description: formOpt(r, "Description"),
	})
	path := app.Base + "/settings"
	if err == nil {
		path = "/w/" + out.Workspace.UrlKey + "/settings"
	}
	done(w, r, path, err, "Workspace updated")
}

func (h *handler) deleteWorkspace(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "settings")
	if app == nil {
		return
	}
	if err := h.engine.DeleteWorkspace(h.ctx(r), &tickets.GetWorkspaceInput{WorkspaceId: app.Workspace.WorkspaceId}); err != nil {
		done(w, r, app.Base+"/settings", err, "")
		return
	}
	redirect(w, r, "/", "success", "Workspace deleted")
}

func (h *handler) createMember(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "settings")
	if app == nil {
		return
	}
	_ = r.ParseForm()
	out, err := h.engine.CreateMember(h.ctx(r), &tickets.CreateMemberInput{
		WorkspaceId: app.Workspace.WorkspaceId, Email: r.FormValue("Email"), DisplayName: strings.TrimSpace(r.FormValue("DisplayName")),
		Role: r.FormValue("Role"), Principal: strings.TrimSpace(r.FormValue("Principal")),
	})
	if err == nil && len(app.Members) == 0 {
		// The first member becomes the acting member.
		http.SetCookie(w, &http.Cookie{Name: actorCookie, Value: out.Member.MemberId, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 365 * 24 * 3600})
	}
	done(w, r, app.Base+"/settings#members", err, "Member added")
}

func (h *handler) updateMember(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	in := &tickets.UpdateMemberInput{MemberId: r.PathValue("id"), Role: formOpt(r, "Role"), DisplayName: formOpt(r, "DisplayName"), Principal: formOpt(r, "Principal")}
	if a := formOpt(r, "Active"); a != nil {
		active := *a == "true"
		in.Active = &active
	}
	_, err := h.engine.UpdateMember(h.ctx(r), in)
	done(w, r, "/w/"+r.PathValue("ws")+"/settings#members", err, "Member updated")
}

func (h *handler) deleteMember(w http.ResponseWriter, r *http.Request) {
	err := h.engine.DeleteMember(h.ctx(r), &tickets.GetMemberInput{MemberId: r.PathValue("id")})
	done(w, r, "/w/"+r.PathValue("ws")+"/settings#members", err, "Member removed")
}

func (h *handler) createTeam(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "settings")
	if app == nil {
		return
	}
	_ = r.ParseForm()
	var members []string
	for _, m := range app.ActiveMembers() {
		members = append(members, m.MemberId)
	}
	out, err := h.engine.CreateTeam(h.ctx(r), &tickets.CreateTeamInput{
		WorkspaceId: app.Workspace.WorkspaceId, Key: strings.ToUpper(strings.TrimSpace(r.FormValue("Key"))),
		Name: strings.TrimSpace(r.FormValue("Name")), Description: r.FormValue("Description"), MemberIds: members,
	})
	if err != nil {
		done(w, r, app.Base+"/settings#teams", err, "")
		return
	}
	redirect(w, r, app.Base+"/issues?team="+out.Team.Key, "success", "Team "+out.Team.Key+" created")
}

func (h *handler) teamSettings(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "settings")
	if app == nil {
		return
	}
	t := app.teamByKey(r.PathValue("team"))
	if t == nil {
		redirect(w, r, app.Base+"/settings", "error", "Team not found")
		return
	}
	app.TeamKey = t.Key
	h.render(w, "team_settings.html", newPage(r, t.Name+" settings", "", app, t))
}

func (h *handler) teamPath(r *http.Request) string {
	return "/w/" + r.PathValue("ws") + "/team/" + r.PathValue("team") + "/settings"
}

func (h *handler) resolveTeam(w http.ResponseWriter, r *http.Request) (*appContext, *tickets.Team) {
	app := h.loadApp(w, r, "settings")
	if app == nil {
		return nil, nil
	}
	t := app.teamByKey(r.PathValue("team"))
	if t == nil {
		redirect(w, r, app.Base+"/settings", "error", "Team not found")
		return nil, nil
	}
	_ = r.ParseForm()
	return app, t
}

func (h *handler) updateTeam(w http.ResponseWriter, r *http.Request) {
	_, t := h.resolveTeam(w, r)
	if t == nil {
		return
	}
	_, err := h.engine.UpdateTeam(h.ctx(r), &tickets.UpdateTeamInput{
		TeamId: t.TeamId, Name: formOpt(r, "Name"), Description: formOpt(r, "Description"), DefaultStateId: formOpt(r, "DefaultStateId"),
	})
	done(w, r, h.teamPath(r), err, "Team updated")
}

func (h *handler) deleteTeam(w http.ResponseWriter, r *http.Request) {
	app, t := h.resolveTeam(w, r)
	if t == nil {
		return
	}
	if err := h.engine.DeleteTeam(h.ctx(r), &tickets.GetTeamInput{TeamId: t.TeamId}); err != nil {
		done(w, r, h.teamPath(r), err, "")
		return
	}
	redirect(w, r, app.Base+"/settings", "success", "Team deleted")
}

func (h *handler) addTeamMember(w http.ResponseWriter, r *http.Request) {
	_, t := h.resolveTeam(w, r)
	if t == nil {
		return
	}
	_, err := h.engine.AddTeamMember(h.ctx(r), &tickets.TeamMemberInput{TeamId: t.TeamId, MemberId: r.FormValue("MemberId")})
	done(w, r, h.teamPath(r), err, "")
}

func (h *handler) removeTeamMember(w http.ResponseWriter, r *http.Request) {
	_, t := h.resolveTeam(w, r)
	if t == nil {
		return
	}
	_, err := h.engine.RemoveTeamMember(h.ctx(r), &tickets.TeamMemberInput{TeamId: t.TeamId, MemberId: r.PathValue("mid")})
	done(w, r, h.teamPath(r), err, "")
}

func (h *handler) createState(w http.ResponseWriter, r *http.Request) {
	_, t := h.resolveTeam(w, r)
	if t == nil {
		return
	}
	_, err := h.engine.CreateWorkflowState(h.ctx(r), &tickets.CreateWorkflowStateInput{
		TeamId: t.TeamId, Name: strings.TrimSpace(r.FormValue("Name")), Type: r.FormValue("Type"), Color: r.FormValue("Color"),
	})
	done(w, r, h.teamPath(r), err, "Status added")
}

func (h *handler) updateState(w http.ResponseWriter, r *http.Request) {
	_, t := h.resolveTeam(w, r)
	if t == nil {
		return
	}
	in := &tickets.UpdateWorkflowStateInput{StateId: r.PathValue("sid"), Name: formOpt(r, "Name"), Color: formOpt(r, "Color")}
	if p := formOpt(r, "Position"); p != nil && *p != "" {
		if f, err := strconv.ParseFloat(*p, 64); err == nil {
			in.Position = &f
		}
	}
	_, err := h.engine.UpdateWorkflowState(h.ctx(r), in)
	done(w, r, h.teamPath(r), err, "Status updated")
}

func (h *handler) deleteState(w http.ResponseWriter, r *http.Request) {
	_, t := h.resolveTeam(w, r)
	if t == nil {
		return
	}
	err := h.engine.DeleteWorkflowState(h.ctx(r), &tickets.DeleteWorkflowStateInput{StateId: r.PathValue("sid")})
	done(w, r, h.teamPath(r), err, "Status deleted")
}

func (h *handler) createLabel(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "settings")
	if app == nil {
		return
	}
	_ = r.ParseForm()
	_, err := h.engine.CreateLabel(h.ctx(r), &tickets.CreateLabelInput{
		WorkspaceId: app.Workspace.WorkspaceId, TeamId: r.FormValue("TeamId"),
		Name: strings.TrimSpace(r.FormValue("Name")), Color: r.FormValue("Color"),
	})
	done(w, r, back(r, app.Base+"/settings#labels"), err, "Label created")
}

func (h *handler) deleteLabel(w http.ResponseWriter, r *http.Request) {
	err := h.engine.DeleteLabel(h.ctx(r), &tickets.DeleteLabelInput{LabelId: r.PathValue("id")})
	done(w, r, "/w/"+r.PathValue("ws")+"/settings#labels", err, "Label deleted")
}

func (h *handler) createWebhook(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "settings")
	if app == nil {
		return
	}
	_ = r.ParseForm()
	out, err := h.engine.CreateWebhook(h.ctx(r), &tickets.CreateWebhookInput{
		WorkspaceId: app.Workspace.WorkspaceId, Url: strings.TrimSpace(r.FormValue("Url")),
		Label: strings.TrimSpace(r.FormValue("Label")), ResourceTypes: r.Form["ResourceTypes"],
	})
	if err != nil {
		done(w, r, app.Base+"/settings#webhooks", err, "")
		return
	}
	v := &settingsView{CreatedWebhook: out.Webhook}
	if hooks, err := h.engine.ListWebhooks(h.ctx(r), &tickets.ListWebhooksInput{WorkspaceId: app.Workspace.WorkspaceId, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}}); err == nil {
		v.Webhooks = hooks.Webhooks
	}
	p := newPage(r, "Settings", "", app, v)
	p.Success = "Webhook created. Copy the signing secret now — it won't be shown again."
	h.render(w, "settings.html", p)
}

type webhookView struct {
	Webhook    *tickets.Webhook
	Deliveries []*tickets.WebhookDelivery
}

func (h *handler) webhook(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "settings")
	if app == nil {
		return
	}
	ctx := h.ctx(r)
	out, err := h.engine.GetWebhook(ctx, &tickets.GetWebhookInput{WebhookId: r.PathValue("id")})
	if err != nil || out.Webhook.WorkspaceId != app.Workspace.WorkspaceId {
		redirect(w, r, app.Base+"/settings#webhooks", "error", "Webhook not found")
		return
	}
	v := &webhookView{Webhook: out.Webhook}
	if d, err := h.engine.ListWebhookDeliveries(ctx, &tickets.ListWebhookDeliveriesInput{WebhookId: out.Webhook.WebhookId, ListInput: tickets.ListInput{MaxResults: 100}}); err == nil {
		v.Deliveries = d.Deliveries
	}
	p := newPage(r, "Webhook", "", app, v)
	p.Refresh = 0
	h.render(w, "webhook.html", p)
}

func (h *handler) updateWebhook(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	in := &tickets.UpdateWebhookInput{WebhookId: r.PathValue("id"), Url: formOpt(r, "Url"), Label: formOpt(r, "Label")}
	if e := formOpt(r, "Enabled"); e != nil {
		enabled := *e == "true"
		in.Enabled = &enabled
	}
	if _, ok := r.PostForm["TypesSubmitted"]; ok {
		rt := r.PostForm["ResourceTypes"]
		if rt == nil {
			rt = []string{}
		}
		in.ResourceTypes = &rt
	}
	_, err := h.engine.UpdateWebhook(h.ctx(r), in)
	done(w, r, "/w/"+r.PathValue("ws")+"/webhook/"+r.PathValue("id"), err, "Webhook updated")
}

func (h *handler) testWebhook(w http.ResponseWriter, r *http.Request) {
	_, err := h.engine.TestWebhook(h.ctx(r), &tickets.GetWebhookInput{WebhookId: r.PathValue("id")})
	done(w, r, "/w/"+r.PathValue("ws")+"/webhook/"+r.PathValue("id"), err, "Test event queued")
}

func (h *handler) deleteWebhook(w http.ResponseWriter, r *http.Request) {
	err := h.engine.DeleteWebhook(h.ctx(r), &tickets.GetWebhookInput{WebhookId: r.PathValue("id")})
	done(w, r, "/w/"+r.PathValue("ws")+"/settings#webhooks", err, "Webhook deleted")
}
