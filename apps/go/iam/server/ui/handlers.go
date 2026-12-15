package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

var all = iam.Page{MaxItems: 1000}

// kindOf maps the {kind} path segment to an engine entity kind.
func kindOf(segment string) (string, bool) {
	switch segment {
	case "users":
		return iam.KindUser, true
	case "groups":
		return iam.KindGroup, true
	case "roles":
		return iam.KindRole, true
	}
	return "", false
}

func entityPath(kind, name string) string { return "/" + kind + "/" + url.PathEscape(name) }

// policiesView is the policy section shared by user, group and role pages.
type policiesView struct {
	Kind     string // users, groups, roles
	Name     string
	Attached []iam.AttachedPolicy
	Inline   map[string]string
	Boundary string
	// Available are the managed policies that can be attached.
	Available []*iam.ManagedPolicy
	// CanBoundary is true for users and roles.
	CanBoundary bool
}

func (h *handler) policiesView(kind, name string, holder iam.PolicyHolder, boundary string) (*policiesView, error) {
	ek, _ := kindOf(kind)
	attached, _, err := h.engine.ListAttachedPolicies(ek, name, "", all)
	if err != nil {
		return nil, err
	}
	available, _, err := h.engine.ListPolicies(iam.ListPoliciesInput{Page: all})
	if err != nil {
		return nil, err
	}
	return &policiesView{Kind: kind, Name: name, Attached: attached, Inline: holder.InlinePolicies,
		Boundary: boundary, Available: available, CanBoundary: ek != iam.KindGroup}, nil
}

// ---------------------------------------------------------------------------
// Dashboard
// ---------------------------------------------------------------------------

func (h *handler) dashboard(w http.ResponseWriter, r *http.Request) {
	summary, err := h.engine.AccountSummary()
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "index.html", page(r, "Dashboard", "home"), map[string]any{
		"Summary": summary, "Endpoint": h.endpoint, "Account": h.engine.AccountID(), "Root": h.engine.RootARN(),
	})
}

// ---------------------------------------------------------------------------
// Users
// ---------------------------------------------------------------------------

// userList is the users page: the rows of the current page and the list
// state (sort and page) of the headers and the pager.
type userList struct {
	Users []*iam.User
	List  sharedui.ListState
}

func (h *handler) users(w http.ResponseWriter, r *http.Request) {
	users, _, err := h.engine.ListUsers("", all)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	list := sharedui.NewList(r, "name", []string{"name", "path", "created"}, len(users)).
		Columns("name", "Name", "path", "Path", "created", "Created")
	sharedui.SortBy(users, list.Sort, func(u *iam.User) sharedui.SortKey {
		switch list.Sort.Key {
		case "path":
			return sharedui.SortKey{Text: u.Path, Tie: u.UserName}
		case "created":
			return sharedui.SortKey{Time: u.CreateDate.Unix(), Text: u.UserName}
		}
		return sharedui.SortKey{Text: u.UserName}
	})
	h.render(w, "users.html", page(r, "Users", "users"), &userList{Users: sharedui.PageSlice(users, list.List), List: list})
}

func (h *handler) createUser(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	_, err := h.engine.CreateUser(iam.CreateUserInput{UserName: name, Path: r.FormValue("path")})
	if err != nil {
		redirect(w, r, "/users", "", err)
		return
	}
	redirect(w, r, entityPath("users", name), "User created", nil)
}

type userView struct {
	User     *iam.User
	Keys     []*iam.AccessKey
	Created  *iam.AccessKey
	Groups   []*iam.Group
	Policies *policiesView
	Endpoint string
}

func (h *handler) user(w http.ResponseWriter, r *http.Request) {
	h.renderUser(w, r, nil)
}

func (h *handler) renderUser(w http.ResponseWriter, r *http.Request, created *iam.AccessKey) {
	u, err := h.engine.GetUser(r.PathValue("name"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	keys, err := h.engine.ListAccessKeys(u.UserName)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	groups, _, err := h.engine.ListGroups("", all)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	pv, err := h.policiesView("users", u.UserName, u.PolicyHolder, u.PermissionsBoundary)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "user.html", page(r, u.UserName, "users"), &userView{User: u, Keys: keys, Created: created, Groups: groups, Policies: pv, Endpoint: h.endpoint})
}

func (h *handler) deleteUser(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := h.engine.DeleteUser(name); err != nil {
		redirect(w, r, entityPath("users", name), "", err)
		return
	}
	redirect(w, r, "/users", "User "+name+" deleted", nil)
}

// bulkOutcome is the result of a bulk action: how many rows it was applied
// to and why the others were skipped.
type bulkOutcome struct {
	done   int
	failed []string
}

// finish redirects to the list with the outcome: success when every selected
// row was handled, otherwise an error that also says how many rows were
// handled before naming the ones that were not.
func (o bulkOutcome) finish(w http.ResponseWriter, r *http.Request, list, success string) {
	if len(o.failed) == 0 {
		redirect(w, r, list, success, nil)
		return
	}
	msg := fmt.Sprintf("%d not deleted: %s", len(o.failed), strings.Join(o.failed, "; "))
	if o.done > 0 {
		msg = success + ". " + msg
	}
	redirect(w, r, list, "", fmt.Errorf("%s", msg))
}

// bulkEntity deletes the users, groups or roles selected on a list page.
// Every selected row is attempted; rows that cannot be deleted (a user that
// still has access keys, a role in an instance profile, ...) are reported
// and the others are deleted.
func (h *handler) bulkEntity(w http.ResponseWriter, r *http.Request) {
	// The route is "POST /{users|groups|roles}/bulk": the kind is the first
	// path segment.
	segment, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	kind, ok := kindOf(segment)
	if !ok {
		http.NotFound(w, r)
		return
	}
	list := "/" + segment
	sel, err := sharedui.ParseBulk(r)
	if err != nil {
		redirect(w, r, list, "", err)
		return
	}
	if sel.Action != "delete" {
		redirect(w, r, list, "", fmt.Errorf("unknown action %q", sel.Action))
		return
	}
	out := bulkOutcome{}
	for _, name := range sel.IDs {
		var err error
		switch kind {
		case iam.KindUser:
			err = h.engine.DeleteUser(name)
		case iam.KindGroup:
			err = h.engine.DeleteGroup(name)
		case iam.KindRole:
			err = h.engine.DeleteRole(name)
		}
		if err != nil {
			out.failed = append(out.failed, name+": "+iam.AsError(err).Message)
			continue
		}
		out.done++
	}
	out.finish(w, r, list, fmt.Sprintf("%d %s deleted", out.done, pluralEntity(kind, out.done)))
}

func pluralEntity(kind string, n int) string {
	switch kind {
	case iam.KindUser:
		if n == 1 {
			return "user"
		}
		return "users"
	case iam.KindGroup:
		if n == 1 {
			return "group"
		}
		return "groups"
	default:
		if n == 1 {
			return "role"
		}
		return "roles"
	}
}

// bulkPolicy deletes the customer managed policies selected on the policies
// page. AWS managed policies cannot be deleted and are reported.
func (h *handler) bulkPolicy(w http.ResponseWriter, r *http.Request) {
	sel, err := sharedui.ParseBulk(r)
	if err != nil {
		redirect(w, r, "/policies", "", err)
		return
	}
	if sel.Action != "delete" {
		redirect(w, r, "/policies", "", fmt.Errorf("unknown action %q", sel.Action))
		return
	}
	out := bulkOutcome{}
	for _, arn := range sel.IDs {
		if err := h.engine.DeletePolicy(arn); err != nil {
			out.failed = append(out.failed, arn+": "+iam.AsError(err).Message)
			continue
		}
		out.done++
	}
	out.finish(w, r, "/policies", fmt.Sprintf("%d policies deleted", out.done))
}

// bulkProvider deletes the identity providers selected on the identity
// providers page.
func (h *handler) bulkProvider(w http.ResponseWriter, r *http.Request) {
	sel, err := sharedui.ParseBulk(r)
	if err != nil {
		redirect(w, r, "/identity-providers", "", err)
		return
	}
	if sel.Action != "delete" {
		redirect(w, r, "/identity-providers", "", fmt.Errorf("unknown action %q", sel.Action))
		return
	}
	out := bulkOutcome{}
	for _, arn := range sel.IDs {
		if err := h.engine.DeleteOpenIDConnectProvider(arn); err != nil {
			out.failed = append(out.failed, arn+": "+iam.AsError(err).Message)
			continue
		}
		out.done++
	}
	out.finish(w, r, "/identity-providers", fmt.Sprintf("%d identity providers deleted", out.done))
}

func (h *handler) createKey(w http.ResponseWriter, r *http.Request) {
	k, err := h.engine.CreateAccessKey(r.PathValue("name"))
	if err != nil {
		redirect(w, r, entityPath("users", r.PathValue("name")), "", err)
		return
	}
	// The secret is shown once, on this response only.
	w.Header().Set("Cache-Control", "no-store")
	r.URL.RawQuery = url.Values{"success": {"Access key created: copy the secret now, it is shown only once"}}.Encode()
	h.renderUser(w, r, k)
}

func (h *handler) keyAction(w http.ResponseWriter, r *http.Request) {
	name, id := r.PathValue("name"), r.PathValue("id")
	var err error
	msg := ""
	switch r.PathValue("action") {
	case "activate":
		err, msg = h.engine.UpdateAccessKey(name, id, iam.StatusActive), "Access key activated"
	case "deactivate":
		err, msg = h.engine.UpdateAccessKey(name, id, iam.StatusInactive), "Access key deactivated"
	case "delete":
		err, msg = h.engine.DeleteAccessKey(name, id), "Access key deleted"
	default:
		http.NotFound(w, r)
		return
	}
	redirect(w, r, entityPath("users", name), msg, err)
}

func (h *handler) addToGroup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	err := h.engine.AddUserToGroup(r.FormValue("group"), name)
	redirect(w, r, entityPath("users", name), "Added to group", err)
}

func (h *handler) removeFromGroup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	err := h.engine.RemoveUserFromGroup(r.PathValue("group"), name)
	redirect(w, r, entityPath("users", name), "Removed from group", err)
}

// ---------------------------------------------------------------------------
// Groups
// ---------------------------------------------------------------------------

func (h *handler) groups(w http.ResponseWriter, r *http.Request) {
	groups, _, err := h.engine.ListGroups("", all)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	list := sharedui.NewList(r, "name", []string{"name", "path", "created"}, len(groups)).
		Columns("name", "Name", "path", "Path", "created", "Created")
	sharedui.SortBy(groups, list.Sort, func(g *iam.Group) sharedui.SortKey {
		switch list.Sort.Key {
		case "path":
			return sharedui.SortKey{Text: g.Path, Tie: g.GroupName}
		case "created":
			return sharedui.SortKey{Time: g.CreateDate.Unix(), Text: g.GroupName}
		}
		return sharedui.SortKey{Text: g.GroupName}
	})
	h.render(w, "groups.html", page(r, "Groups", "groups"), &groupList{Groups: sharedui.PageSlice(groups, list.List), List: list})
}

// groupList is the groups page: the rows of the current page and the list
// state (sort and page) of the headers and the pager.
type groupList struct {
	Groups []*iam.Group
	List   sharedui.ListState
}

func (h *handler) createGroup(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	if _, err := h.engine.CreateGroup(name, r.FormValue("path")); err != nil {
		redirect(w, r, "/groups", "", err)
		return
	}
	redirect(w, r, entityPath("groups", name), "Group created", nil)
}

func (h *handler) group(w http.ResponseWriter, r *http.Request) {
	g, members, _, err := h.engine.GetGroup(r.PathValue("name"), all)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	pv, err := h.policiesView("groups", g.GroupName, g.PolicyHolder, "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "group.html", page(r, g.GroupName, "groups"), map[string]any{"Group": g, "Members": members, "Policies": pv})
}

func (h *handler) deleteGroup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := h.engine.DeleteGroup(name); err != nil {
		redirect(w, r, entityPath("groups", name), "", err)
		return
	}
	redirect(w, r, "/groups", "Group "+name+" deleted", nil)
}

// ---------------------------------------------------------------------------
// Roles
// ---------------------------------------------------------------------------

func (h *handler) roles(w http.ResponseWriter, r *http.Request) {
	roles, _, err := h.engine.ListRoles("", all)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	list := sharedui.NewList(r, "name", []string{"name", "path", "created", "used"}, len(roles)).
		Columns("name", "Name", "path", "Path", "created", "Created", "used", "Last used")
	sharedui.SortBy(roles, list.Sort, func(role *iam.Role) sharedui.SortKey {
		switch list.Sort.Key {
		case "path":
			return sharedui.SortKey{Text: role.Path, Tie: role.RoleName}
		case "created":
			return sharedui.SortKey{Time: role.CreateDate.Unix(), Text: role.RoleName}
		case "used":
			return sharedui.SortKey{Time: timePtr(role.LastUsedDate), Text: role.RoleName}
		}
		return sharedui.SortKey{Text: role.RoleName}
	})
	h.render(w, "roles.html", page(r, "Roles", "roles"), &roleList{
		Roles: sharedui.PageSlice(roles, list.List), List: list, Account: h.engine.AccountID(),
	})
}

// roleList is the roles page: the rows of the current page, the list state
// (sort and page) of the headers and the pager, and the account of the trust
// policy example.
type roleList struct {
	Roles   []*iam.Role
	List    sharedui.ListState
	Account string
}

// timePtr is the Unix time of an optional date, 0 when it is not set (a
// missing date sorts last).
func timePtr(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

func (h *handler) createRole(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	_, err := h.engine.CreateRole(iam.CreateRoleInput{RoleName: name, Path: r.FormValue("path"),
		AssumeRolePolicyDocument: r.FormValue("trust"), Description: r.FormValue("description")})
	if err != nil {
		redirect(w, r, "/roles", "", err)
		return
	}
	redirect(w, r, entityPath("roles", name), "Role created", nil)
}

func (h *handler) role(w http.ResponseWriter, r *http.Request) {
	role, err := h.engine.GetRole(r.PathValue("name"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	pv, err := h.policiesView("roles", role.RoleName, role.PolicyHolder, role.PermissionsBoundary)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	profiles, _, err := h.engine.ListInstanceProfilesForRole(role.RoleName, iam.Page{MaxItems: 1000})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "role.html", page(r, role.RoleName, "roles"), map[string]any{"Role": role, "Policies": pv,
		"InstanceProfiles": profiles, "Endpoint": h.endpoint})
}

func (h *handler) deleteRole(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := h.engine.DeleteRole(name); err != nil {
		redirect(w, r, entityPath("roles", name), "", err)
		return
	}
	redirect(w, r, "/roles", "Role "+name+" deleted", nil)
}

func (h *handler) updateTrust(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	err := h.engine.UpdateAssumeRolePolicy(name, r.FormValue("document"))
	redirect(w, r, entityPath("roles", name), "Trust policy updated", err)
}

// ---------------------------------------------------------------------------
// Entity policies
// ---------------------------------------------------------------------------

func (h *handler) entity(w http.ResponseWriter, r *http.Request) (kindSegment, kind, name string, ok bool) {
	kindSegment, _, _ = strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	kind, ok = kindOf(kindSegment)
	if !ok {
		http.NotFound(w, r)
	}
	return kindSegment, kind, r.PathValue("name"), ok
}

func (h *handler) attach(w http.ResponseWriter, r *http.Request) {
	seg, kind, name, ok := h.entity(w, r)
	if !ok {
		return
	}
	err := h.engine.AttachPolicy(kind, name, r.FormValue("arn"))
	redirect(w, r, entityPath(seg, name), "Policy attached", err)
}

func (h *handler) detach(w http.ResponseWriter, r *http.Request) {
	seg, kind, name, ok := h.entity(w, r)
	if !ok {
		return
	}
	err := h.engine.DetachPolicy(kind, name, r.FormValue("arn"))
	redirect(w, r, entityPath(seg, name), "Policy detached", err)
}

func (h *handler) putInline(w http.ResponseWriter, r *http.Request) {
	seg, kind, name, ok := h.entity(w, r)
	if !ok {
		return
	}
	err := h.engine.PutInlinePolicy(kind, name, strings.TrimSpace(r.FormValue("name")), r.FormValue("document"))
	redirect(w, r, entityPath(seg, name), "Inline policy saved", err)
}

func (h *handler) deleteInline(w http.ResponseWriter, r *http.Request) {
	seg, kind, name, ok := h.entity(w, r)
	if !ok {
		return
	}
	err := h.engine.DeleteInlinePolicy(kind, name, r.PathValue("policy"))
	redirect(w, r, entityPath(seg, name), "Inline policy deleted", err)
}

func (h *handler) setBoundary(w http.ResponseWriter, r *http.Request) {
	seg, kind, name, ok := h.entity(w, r)
	if !ok {
		return
	}
	err := h.engine.PutPermissionsBoundary(kind, name, r.FormValue("arn"))
	redirect(w, r, entityPath(seg, name), "Permissions boundary updated", err)
}

// ---------------------------------------------------------------------------
// Managed policies
// ---------------------------------------------------------------------------

func (h *handler) policies(w http.ResponseWriter, r *http.Request) {
	scope := r.URL.Query().Get("scope")
	policies, _, err := h.engine.ListPolicies(iam.ListPoliciesInput{Scope: scope, Page: all})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	list := sharedui.NewList(r, "name", []string{"name", "type", "attachments", "description"}, len(policies)).
		Columns("name", "Name", "type", "Type", "attachments", "Attachments", "description", "Description")
	sharedui.SortBy(policies, list.Sort, func(p *iam.ManagedPolicy) sharedui.SortKey {
		switch list.Sort.Key {
		case "type":
			kind := "AWS managed"
			if !p.AWSManaged {
				kind = "Customer managed"
			}
			return sharedui.SortKey{Text: kind, Tie: p.PolicyName}
		case "attachments":
			return sharedui.SortKey{Number: float64(p.AttachmentCount), Tie: p.PolicyName}
		case "description":
			return sharedui.SortKey{Text: p.Description, Tie: p.PolicyName}
		}
		return sharedui.SortKey{Text: p.PolicyName}
	})
	h.render(w, "policies.html", page(r, "Policies", "policies"), &policyList{
		Policies: sharedui.PageSlice(policies, list.List), List: list, Scope: scope,
	})
}

// policyList is the policies page: the rows of the current page, the list
// state (sort and page) of the headers and the pager, and the scope filter.
type policyList struct {
	Policies []*iam.ManagedPolicy
	List     sharedui.ListState
	Scope    string
}

func policyPath(arn string) string { return "/policy?arn=" + url.QueryEscape(arn) }

func (h *handler) createPolicy(w http.ResponseWriter, r *http.Request) {
	p, err := h.engine.CreatePolicy(iam.CreatePolicyInput{PolicyName: strings.TrimSpace(r.FormValue("name")),
		Path: r.FormValue("path"), PolicyDocument: r.FormValue("document"), Description: r.FormValue("description")})
	if err != nil {
		redirect(w, r, "/policies", "", err)
		return
	}
	redirect(w, r, policyPath(p.Arn), "Policy created", nil)
}

func (h *handler) policy(w http.ResponseWriter, r *http.Request) {
	arn := r.URL.Query().Get("arn")
	p, err := h.engine.GetPolicy(arn)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	versions, err := h.engine.ListPolicyVersions(arn)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ents, err := h.engine.ListEntitiesForPolicy(arn)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "policy.html", page(r, p.PolicyName, "policies"), map[string]any{
		"Policy": p, "Versions": versions, "Entities": ents, "Document": prettyJSON(p.DefaultDocument()),
	})
}

func (h *handler) deletePolicy(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("arn")
	if err := h.engine.DeletePolicy(arn); err != nil {
		redirect(w, r, policyPath(arn), "", err)
		return
	}
	redirect(w, r, "/policies", "Policy deleted", nil)
}

func (h *handler) createVersion(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("arn")
	_, err := h.engine.CreatePolicyVersion(arn, r.FormValue("document"), true)
	redirect(w, r, policyPath(arn), "New default version created", err)
}

func (h *handler) setDefaultVersion(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("arn")
	err := h.engine.SetDefaultPolicyVersion(arn, r.FormValue("version"))
	redirect(w, r, policyPath(arn), "Default version set", err)
}

// ---------------------------------------------------------------------------
// Policy simulator
// ---------------------------------------------------------------------------

type simulatorView struct {
	Principals []string
	Principal  string
	Actions    string
	Resources  string
	Results    []iam.SimulationResult
}

func (h *handler) principals() []string {
	var out []string
	users, _, _ := h.engine.ListUsers("", all)
	for _, u := range users {
		out = append(out, u.Arn)
	}
	groups, _, _ := h.engine.ListGroups("", all)
	for _, g := range groups {
		out = append(out, g.Arn)
	}
	roles, _, _ := h.engine.ListRoles("", all)
	for _, r := range roles {
		out = append(out, r.Arn)
	}
	sort.Strings(out)
	return out
}

func (h *handler) simulator(w http.ResponseWriter, r *http.Request) {
	h.render(w, "simulator.html", page(r, "Policy simulator", "simulator"), &simulatorView{Principals: h.principals(), Resources: "*"})
}

func (h *handler) simulate(w http.ResponseWriter, r *http.Request) {
	v := &simulatorView{Principals: h.principals(), Principal: r.FormValue("principal"),
		Actions: r.FormValue("actions"), Resources: r.FormValue("resources")}
	p := page(r, "Policy simulator", "simulator")
	id, err := h.engine.PrincipalIdentity(v.Principal)
	if err == nil {
		v.Results, err = h.engine.Simulate(iam.SimulationInput{
			Identity: id, Actions: splitList(v.Actions), Resources: splitList(v.Resources), Context: iampolicy.Context{},
		})
	}
	if err != nil {
		p.Error = iam.AsError(err).Message
	}
	h.render(w, "simulator.html", p, v)
}

func splitList(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' || r == '\r' }) {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func prettyJSON(doc string) string {
	var v any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		return doc
	}
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return doc
	}
	return string(out)
}
