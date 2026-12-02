package handlers

import (
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
)

func required(c *call, names ...string) error {
	for _, n := range names {
		if c.get(n) == "" {
			return &iam.Error{Code: "ValidationError", Message: "1 validation error detected: Value null at '" + lowerFirst(n) + "' failed to satisfy constraint: Member must not be null", Status: http.StatusBadRequest}
		}
	}
	return nil
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// userName returns UserName or, when omitted, the calling user (AWS defaults
// self-service actions to the caller).
func (c *call) userName() string {
	if n := c.get("UserName"); n != "" {
		return n
	}
	return c.caller.UserName
}

// ARNs used to authorize each action (resolved from the request, so they
// exist even when the entity does not).
func (h *Handler) userARN(c *call) string { return h.entityARN("user", c.get("Path"), c.userName()) }
func (h *Handler) groupARN(c *call) string {
	return h.entityARN("group", c.get("Path"), c.get("GroupName"))
}
func (h *Handler) roleARN(c *call) string {
	return h.entityARN("role", c.get("Path"), c.get("RoleName"))
}
func (h *Handler) policyARN(c *call) string {
	if arn := c.get("PolicyArn"); arn != "" {
		return arn
	}
	return h.engine.PolicyARN(pathOr(c.get("Path")), c.get("PolicyName"))
}

// entityARN returns the ARN of an existing user, group or role (with its
// real path), or builds it from the request.
func (h *Handler) entityARN(kind, path, name string) string {
	switch kind {
	case "user":
		if u, err := h.engine.GetUser(name); err == nil {
			return u.Arn
		}
		return h.engine.UserARN(pathOr(path), name)
	case "group":
		if g, _, _, err := h.engine.GetGroup(name, iam.Page{MaxItems: 1}); err == nil {
			return g.Arn
		}
		return h.engine.GroupARN(pathOr(path), name)
	default:
		if r, err := h.engine.GetRole(name); err == nil {
			return r.Arn
		}
		return h.engine.RoleARN(pathOr(path), name)
	}
}

func pathOr(p string) string {
	if p == "" {
		return "/"
	}
	return p
}

func star(*Handler, *call) string { return "*" }

func registerIAM(h *Handler) {
	user := (*Handler).userARN
	group := (*Handler).groupARN
	role := (*Handler).roleARN
	policy := (*Handler).policyARN
	reg := func(name string, resource func(*Handler, *call) string, run func(*Handler, *call) (any, error)) {
		h.register("iam", name, resource, run)
	}

	// Users
	reg("CreateUser", user, func(h *Handler, c *call) (any, error) {
		if err := required(c, "UserName"); err != nil {
			return nil, err
		}
		u, err := h.engine.CreateUser(iam.CreateUserInput{UserName: c.get("UserName"), Path: c.get("Path"),
			PermissionsBoundary: c.get("PermissionsBoundary"), Tags: c.tags("Tags")})
		if err != nil {
			return nil, err
		}
		return struct {
			User xmlUser `xml:"User"`
		}{userXML(u, true)}, nil
	})
	reg("GetUser", user, func(h *Handler, c *call) (any, error) {
		name := c.userName()
		if name == "" {
			if c.caller.Type == iampolicy.TypeRoot {
				return struct {
					User xmlUser `xml:"User"`
				}{xmlUser{UserID: c.caller.Account, Arn: c.caller.ARN, CreateDate: isoTime(timeZero())}}, nil
			}
			return nil, &iam.Error{Code: "ValidationError", Message: "Must specify userName when calling with non-User credentials", Status: http.StatusBadRequest}
		}
		u, err := h.engine.GetUser(name)
		if err != nil {
			return nil, err
		}
		return struct {
			User xmlUser `xml:"User"`
		}{userXML(u, true)}, nil
	})
	reg("ListUsers", star, func(h *Handler, c *call) (any, error) {
		p, err := c.page()
		if err != nil {
			return nil, err
		}
		users, marker, err := h.engine.ListUsers(c.get("PathPrefix"), p)
		if err != nil {
			return nil, err
		}
		out := make([]xmlUser, len(users))
		for i, u := range users {
			out[i] = userXML(u, false)
		}
		return struct {
			Users []xmlUser `xml:"Users>member"`
			paging
		}{out, newPaging(marker)}, nil
	})
	reg("UpdateUser", user, func(h *Handler, c *call) (any, error) {
		if err := required(c, "UserName"); err != nil {
			return nil, err
		}
		return nil, h.engine.UpdateUser(c.get("UserName"), c.get("NewUserName"), c.get("NewPath"))
	})
	reg("DeleteUser", user, func(h *Handler, c *call) (any, error) {
		if err := required(c, "UserName"); err != nil {
			return nil, err
		}
		return nil, h.engine.DeleteUser(c.get("UserName"))
	})
	reg("TagUser", user, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.TagUser(c.get("UserName"), c.tags("Tags"))
	})
	reg("UntagUser", user, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.UntagUser(c.get("UserName"), c.list("TagKeys"))
	})
	reg("ListUserTags", user, func(h *Handler, c *call) (any, error) {
		u, err := h.engine.GetUser(c.get("UserName"))
		if err != nil {
			return nil, err
		}
		return tagList(u.Tags), nil
	})
	reg("PutUserPermissionsBoundary", user, func(h *Handler, c *call) (any, error) {
		if err := required(c, "UserName", "PermissionsBoundary"); err != nil {
			return nil, err
		}
		return nil, h.engine.PutPermissionsBoundary(iam.KindUser, c.get("UserName"), c.get("PermissionsBoundary"))
	})
	reg("DeleteUserPermissionsBoundary", user, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.PutPermissionsBoundary(iam.KindUser, c.get("UserName"), "")
	})

	// Groups
	reg("CreateGroup", group, func(h *Handler, c *call) (any, error) {
		if err := required(c, "GroupName"); err != nil {
			return nil, err
		}
		g, err := h.engine.CreateGroup(c.get("GroupName"), c.get("Path"))
		if err != nil {
			return nil, err
		}
		return struct {
			Group xmlGroup `xml:"Group"`
		}{groupXML(g)}, nil
	})
	reg("GetGroup", group, func(h *Handler, c *call) (any, error) {
		p, err := c.page()
		if err != nil {
			return nil, err
		}
		g, members, marker, err := h.engine.GetGroup(c.get("GroupName"), p)
		if err != nil {
			return nil, err
		}
		users := make([]xmlUser, len(members))
		for i, u := range members {
			users[i] = userXML(u, false)
		}
		return struct {
			Group xmlGroup  `xml:"Group"`
			Users []xmlUser `xml:"Users>member"`
			paging
		}{groupXML(g), users, newPaging(marker)}, nil
	})
	reg("ListGroups", star, func(h *Handler, c *call) (any, error) {
		p, err := c.page()
		if err != nil {
			return nil, err
		}
		groups, marker, err := h.engine.ListGroups(c.get("PathPrefix"), p)
		if err != nil {
			return nil, err
		}
		return groupList(groups, marker), nil
	})
	reg("ListGroupsForUser", user, func(h *Handler, c *call) (any, error) {
		p, err := c.page()
		if err != nil {
			return nil, err
		}
		groups, marker, err := h.engine.ListGroupsForUser(c.get("UserName"), p)
		if err != nil {
			return nil, err
		}
		return groupList(groups, marker), nil
	})
	reg("UpdateGroup", group, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.UpdateGroup(c.get("GroupName"), c.get("NewGroupName"), c.get("NewPath"))
	})
	reg("DeleteGroup", group, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.DeleteGroup(c.get("GroupName"))
	})
	reg("AddUserToGroup", group, func(h *Handler, c *call) (any, error) {
		if err := required(c, "GroupName", "UserName"); err != nil {
			return nil, err
		}
		return nil, h.engine.AddUserToGroup(c.get("GroupName"), c.get("UserName"))
	})
	reg("RemoveUserFromGroup", group, func(h *Handler, c *call) (any, error) {
		if err := required(c, "GroupName", "UserName"); err != nil {
			return nil, err
		}
		return nil, h.engine.RemoveUserFromGroup(c.get("GroupName"), c.get("UserName"))
	})

	// Roles
	reg("CreateRole", role, func(h *Handler, c *call) (any, error) {
		if err := required(c, "RoleName", "AssumeRolePolicyDocument"); err != nil {
			return nil, err
		}
		maxDuration, err := c.int("MaxSessionDuration")
		if err != nil {
			return nil, err
		}
		r, err := h.engine.CreateRole(iam.CreateRoleInput{
			RoleName: c.get("RoleName"), Path: c.get("Path"), AssumeRolePolicyDocument: c.get("AssumeRolePolicyDocument"),
			Description: c.get("Description"), MaxSessionDuration: maxDuration,
			PermissionsBoundary: c.get("PermissionsBoundary"), Tags: c.tags("Tags"),
		})
		if err != nil {
			return nil, err
		}
		return struct {
			Role xmlRole `xml:"Role"`
		}{roleXML(r, true)}, nil
	})
	reg("GetRole", role, func(h *Handler, c *call) (any, error) {
		r, err := h.engine.GetRole(c.get("RoleName"))
		if err != nil {
			return nil, err
		}
		return struct {
			Role xmlRole `xml:"Role"`
		}{roleXML(r, true)}, nil
	})
	reg("ListRoles", star, func(h *Handler, c *call) (any, error) {
		p, err := c.page()
		if err != nil {
			return nil, err
		}
		roles, marker, err := h.engine.ListRoles(c.get("PathPrefix"), p)
		if err != nil {
			return nil, err
		}
		out := make([]xmlRole, len(roles))
		for i, r := range roles {
			out[i] = roleXML(r, false)
		}
		return struct {
			Roles []xmlRole `xml:"Roles>member"`
			paging
		}{out, newPaging(marker)}, nil
	})
	reg("UpdateRole", role, func(h *Handler, c *call) (any, error) {
		maxDuration, err := c.int("MaxSessionDuration")
		if err != nil {
			return nil, err
		}
		var desc *string
		if _, ok := c.params["Description"]; ok {
			d := c.get("Description")
			desc = &d
		}
		_, err = h.engine.UpdateRole(c.get("RoleName"), desc, maxDuration)
		return nil, err
	})
	reg("UpdateRoleDescription", role, func(h *Handler, c *call) (any, error) {
		d := c.get("Description")
		r, err := h.engine.UpdateRole(c.get("RoleName"), &d, 0)
		if err != nil {
			return nil, err
		}
		return struct {
			Role xmlRole `xml:"Role"`
		}{roleXML(r, true)}, nil
	})
	reg("UpdateAssumeRolePolicy", role, func(h *Handler, c *call) (any, error) {
		if err := required(c, "RoleName", "PolicyDocument"); err != nil {
			return nil, err
		}
		return nil, h.engine.UpdateAssumeRolePolicy(c.get("RoleName"), c.get("PolicyDocument"))
	})
	reg("DeleteRole", role, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.DeleteRole(c.get("RoleName"))
	})
	reg("TagRole", role, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.TagRole(c.get("RoleName"), c.tags("Tags"))
	})
	reg("UntagRole", role, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.UntagRole(c.get("RoleName"), c.list("TagKeys"))
	})
	reg("ListRoleTags", role, func(h *Handler, c *call) (any, error) {
		r, err := h.engine.GetRole(c.get("RoleName"))
		if err != nil {
			return nil, err
		}
		return tagList(r.Tags), nil
	})
	reg("PutRolePermissionsBoundary", role, func(h *Handler, c *call) (any, error) {
		if err := required(c, "RoleName", "PermissionsBoundary"); err != nil {
			return nil, err
		}
		return nil, h.engine.PutPermissionsBoundary(iam.KindRole, c.get("RoleName"), c.get("PermissionsBoundary"))
	})
	reg("DeleteRolePermissionsBoundary", role, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.PutPermissionsBoundary(iam.KindRole, c.get("RoleName"), "")
	})

	registerPolicies(h, user, group, role, policy)
	registerAccessKeys(h, user)
	registerAccount(h)
	registerInstanceProfiles(h, role)
	registerOIDC(h)
}

func groupList(groups []*iam.Group, marker string) any {
	out := make([]xmlGroup, len(groups))
	for i, g := range groups {
		out[i] = groupXML(g)
	}
	return struct {
		Groups []xmlGroup `xml:"Groups>member"`
		paging
	}{out, newPaging(marker)}
}

func tagList(tags []iam.Tag) any {
	out := []xmlTag{}
	if t := tagsXML(tags); t != nil {
		out = *t
	}
	return struct {
		Tags []xmlTag `xml:"Tags>member"`
		paging
	}{out, paging{}}
}
