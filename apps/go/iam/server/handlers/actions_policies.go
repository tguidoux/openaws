package handlers

import (
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
)

func timeZero() time.Time { return time.Unix(0, 0) }

// inlineKinds maps the entity of inline/attached policy actions.
var inlineKinds = []struct {
	suffix, kind, nameParam string
}{
	{"User", iam.KindUser, "UserName"},
	{"Group", iam.KindGroup, "GroupName"},
	{"Role", iam.KindRole, "RoleName"},
}

func registerPolicies(h *Handler, user, group, role, policy func(*Handler, *call) string) {
	reg := func(name string, resource func(*Handler, *call) string, run func(*Handler, *call) (any, error)) {
		h.register("iam", name, resource, run)
	}
	resources := map[string]func(*Handler, *call) string{iam.KindUser: user, iam.KindGroup: group, iam.KindRole: role}

	// Managed policies
	reg("CreatePolicy", policy, func(h *Handler, c *call) (any, error) {
		if err := required(c, "PolicyName", "PolicyDocument"); err != nil {
			return nil, err
		}
		p, err := h.engine.CreatePolicy(iam.CreatePolicyInput{PolicyName: c.get("PolicyName"), Path: c.get("Path"),
			PolicyDocument: c.get("PolicyDocument"), Description: c.get("Description"), Tags: c.tags("Tags")})
		if err != nil {
			return nil, err
		}
		return struct {
			Policy xmlPolicy `xml:"Policy"`
		}{policyXML(p, true)}, nil
	})
	reg("GetPolicy", policy, func(h *Handler, c *call) (any, error) {
		p, err := h.engine.GetPolicy(c.get("PolicyArn"))
		if err != nil {
			return nil, err
		}
		return struct {
			Policy xmlPolicy `xml:"Policy"`
		}{policyXML(p, true)}, nil
	})
	reg("ListPolicies", star, func(h *Handler, c *call) (any, error) {
		p, err := c.page()
		if err != nil {
			return nil, err
		}
		policies, marker, err := h.engine.ListPolicies(iam.ListPoliciesInput{Scope: c.get("Scope"), OnlyAttached: c.bool("OnlyAttached"),
			PathPrefix: c.get("PathPrefix"), Page: p})
		if err != nil {
			return nil, err
		}
		out := make([]xmlPolicy, len(policies))
		for i, p := range policies {
			out[i] = policyXML(p, false)
		}
		return struct {
			Policies []xmlPolicy `xml:"Policies>member"`
			paging
		}{out, newPaging(marker)}, nil
	})
	reg("DeletePolicy", policy, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.DeletePolicy(c.get("PolicyArn"))
	})
	reg("CreatePolicyVersion", policy, func(h *Handler, c *call) (any, error) {
		if err := required(c, "PolicyArn", "PolicyDocument"); err != nil {
			return nil, err
		}
		v, err := h.engine.CreatePolicyVersion(c.get("PolicyArn"), c.get("PolicyDocument"), c.bool("SetAsDefault"))
		if err != nil {
			return nil, err
		}
		return struct {
			PolicyVersion xmlPolicyVersion `xml:"PolicyVersion"`
		}{versionXML(*v, false)}, nil
	})
	reg("GetPolicyVersion", policy, func(h *Handler, c *call) (any, error) {
		v, err := h.engine.GetPolicyVersion(c.get("PolicyArn"), c.get("VersionId"))
		if err != nil {
			return nil, err
		}
		return struct {
			PolicyVersion xmlPolicyVersion `xml:"PolicyVersion"`
		}{versionXML(*v, true)}, nil
	})
	reg("ListPolicyVersions", policy, func(h *Handler, c *call) (any, error) {
		versions, err := h.engine.ListPolicyVersions(c.get("PolicyArn"))
		if err != nil {
			return nil, err
		}
		out := make([]xmlPolicyVersion, len(versions))
		for i, v := range versions {
			out[i] = versionXML(v, false)
		}
		return struct {
			Versions []xmlPolicyVersion `xml:"Versions>member"`
			paging
		}{out, paging{}}, nil
	})
	reg("SetDefaultPolicyVersion", policy, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.SetDefaultPolicyVersion(c.get("PolicyArn"), c.get("VersionId"))
	})
	reg("DeletePolicyVersion", policy, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.DeletePolicyVersion(c.get("PolicyArn"), c.get("VersionId"))
	})
	reg("TagPolicy", policy, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.TagPolicy(c.get("PolicyArn"), c.tags("Tags"))
	})
	reg("UntagPolicy", policy, func(h *Handler, c *call) (any, error) {
		return nil, h.engine.UntagPolicy(c.get("PolicyArn"), c.list("TagKeys"))
	})
	reg("ListPolicyTags", policy, func(h *Handler, c *call) (any, error) {
		p, err := h.engine.GetPolicy(c.get("PolicyArn"))
		if err != nil {
			return nil, err
		}
		return tagList(p.Tags), nil
	})
	reg("ListEntitiesForPolicy", policy, func(h *Handler, c *call) (any, error) {
		ents, err := h.engine.ListEntitiesForPolicy(c.get("PolicyArn"))
		if err != nil {
			return nil, err
		}
		type userEntry struct {
			UserName string `xml:"UserName"`
			UserID   string `xml:"UserId"`
		}
		type groupEntry struct {
			GroupName string `xml:"GroupName"`
			GroupID   string `xml:"GroupId"`
		}
		type roleEntry struct {
			RoleName string `xml:"RoleName"`
			RoleID   string `xml:"RoleId"`
		}
		out := struct {
			PolicyUsers  []userEntry  `xml:"PolicyUsers>member"`
			PolicyGroups []groupEntry `xml:"PolicyGroups>member"`
			PolicyRoles  []roleEntry  `xml:"PolicyRoles>member"`
			paging
		}{}
		for _, u := range ents.Users {
			out.PolicyUsers = append(out.PolicyUsers, userEntry{u.UserName, u.UserID})
		}
		for _, g := range ents.Groups {
			out.PolicyGroups = append(out.PolicyGroups, groupEntry{g.GroupName, g.GroupID})
		}
		for _, r := range ents.Roles {
			out.PolicyRoles = append(out.PolicyRoles, roleEntry{r.RoleName, r.RoleID})
		}
		return out, nil
	})

	// Inline and attached policies of users, groups and roles.
	for _, k := range inlineKinds {
		k := k
		resource := resources[k.kind]
		reg("Put"+k.suffix+"Policy", resource, func(h *Handler, c *call) (any, error) {
			if err := required(c, k.nameParam, "PolicyName", "PolicyDocument"); err != nil {
				return nil, err
			}
			return nil, h.engine.PutInlinePolicy(k.kind, c.get(k.nameParam), c.get("PolicyName"), c.get("PolicyDocument"))
		})
		reg("Get"+k.suffix+"Policy", resource, func(h *Handler, c *call) (any, error) {
			doc, err := h.engine.GetInlinePolicy(k.kind, c.get(k.nameParam), c.get("PolicyName"))
			if err != nil {
				return nil, err
			}
			return inlinePolicyResult(k.suffix, c.get(k.nameParam), c.get("PolicyName"), doc), nil
		})
		reg("Delete"+k.suffix+"Policy", resource, func(h *Handler, c *call) (any, error) {
			return nil, h.engine.DeleteInlinePolicy(k.kind, c.get(k.nameParam), c.get("PolicyName"))
		})
		reg("List"+k.suffix+"Policies", resource, func(h *Handler, c *call) (any, error) {
			p, err := c.page()
			if err != nil {
				return nil, err
			}
			names, marker, err := h.engine.ListInlinePolicies(k.kind, c.get(k.nameParam), p)
			if err != nil {
				return nil, err
			}
			return struct {
				PolicyNames []string `xml:"PolicyNames>member"`
				paging
			}{names, newPaging(marker)}, nil
		})
		reg("Attach"+k.suffix+"Policy", resource, func(h *Handler, c *call) (any, error) {
			if err := required(c, k.nameParam, "PolicyArn"); err != nil {
				return nil, err
			}
			return nil, h.engine.AttachPolicy(k.kind, c.get(k.nameParam), c.get("PolicyArn"))
		})
		reg("Detach"+k.suffix+"Policy", resource, func(h *Handler, c *call) (any, error) {
			return nil, h.engine.DetachPolicy(k.kind, c.get(k.nameParam), c.get("PolicyArn"))
		})
		reg("ListAttached"+k.suffix+"Policies", resource, func(h *Handler, c *call) (any, error) {
			p, err := c.page()
			if err != nil {
				return nil, err
			}
			attached, marker, err := h.engine.ListAttachedPolicies(k.kind, c.get(k.nameParam), c.get("PathPrefix"), p)
			if err != nil {
				return nil, err
			}
			out := make([]xmlAttachedPolicy, len(attached))
			for i, a := range attached {
				out[i] = xmlAttachedPolicy{PolicyName: a.PolicyName, PolicyArn: a.PolicyArn}
			}
			return struct {
				AttachedPolicies []xmlAttachedPolicy `xml:"AttachedPolicies>member"`
				paging
			}{out, newPaging(marker)}, nil
		})
	}

	// Policy simulator
	reg("SimulatePrincipalPolicy", star, func(h *Handler, c *call) (any, error) {
		if err := required(c, "PolicySourceArn"); err != nil {
			return nil, err
		}
		id, err := h.engine.PrincipalIdentity(c.get("PolicySourceArn"))
		if err != nil {
			return nil, err
		}
		return h.simulate(c, id)
	})
	reg("SimulateCustomPolicy", star, func(h *Handler, c *call) (any, error) {
		if len(c.list("PolicyInputList")) == 0 {
			return nil, &iam.Error{Code: "InvalidInput", Message: "PolicyInputList is required", Status: 400}
		}
		return h.simulate(c, nil)
	})
}

func inlinePolicyResult(kind, entity, policyName, doc string) any {
	encoded := iam.EncodeDocument(doc)
	switch kind {
	case "User":
		return struct {
			UserName       string `xml:"UserName"`
			PolicyName     string `xml:"PolicyName"`
			PolicyDocument string `xml:"PolicyDocument"`
		}{entity, policyName, encoded}
	case "Group":
		return struct {
			GroupName      string `xml:"GroupName"`
			PolicyName     string `xml:"PolicyName"`
			PolicyDocument string `xml:"PolicyDocument"`
		}{entity, policyName, encoded}
	default:
		return struct {
			RoleName       string `xml:"RoleName"`
			PolicyName     string `xml:"PolicyName"`
			PolicyDocument string `xml:"PolicyDocument"`
		}{entity, policyName, encoded}
	}
}

type xmlStatement struct {
	SourcePolicyID   string `xml:"SourcePolicyId"`
	SourcePolicyType string `xml:"SourcePolicyType"`
}

type xmlEvaluation struct {
	EvalActionName    string         `xml:"EvalActionName"`
	EvalResourceName  string         `xml:"EvalResourceName"`
	EvalDecision      string         `xml:"EvalDecision"`
	MatchedStatements []xmlStatement `xml:"MatchedStatements>member"`
	MissingContext    []string       `xml:"MissingContextValues>member"`
}

func (h *Handler) simulate(c *call, id *iampolicy.Identity) (any, error) {
	ctx := iampolicy.Context{}
	for i := 1; ; i++ {
		prefix := "ContextEntries.member." + itoa(i)
		k, ok := c.params[prefix+".ContextKeyName"]
		if !ok {
			break
		}
		var values []string
		for j := 1; ; j++ {
			v, ok := c.params[prefix+".ContextKeyValues.member."+itoa(j)]
			if !ok {
				break
			}
			values = append(values, v[0])
		}
		ctx.SetMulti(k[0], values)
	}
	results, err := h.engine.Simulate(iam.SimulationInput{
		Identity: id, Policies: c.list("PolicyInputList"), Boundaries: c.list("PermissionsBoundaryPolicyInputList"),
		ResourcePolicy: c.get("ResourcePolicy"), CallerArn: c.get("CallerArn"),
		Actions: c.list("ActionNames"), Resources: c.list("ResourceArns"), Context: ctx,
	})
	if err != nil {
		return nil, err
	}
	out := make([]xmlEvaluation, len(results))
	for i, r := range results {
		ev := xmlEvaluation{EvalActionName: r.Action, EvalResourceName: r.Resource, EvalDecision: r.Decision}
		for _, m := range r.Matched {
			ev.MatchedStatements = append(ev.MatchedStatements, xmlStatement{SourcePolicyID: m, SourcePolicyType: "IAM Policy"})
		}
		out[i] = ev
	}
	return struct {
		EvaluationResults []xmlEvaluation `xml:"EvaluationResults>member"`
		paging
	}{out, paging{}}, nil
}
