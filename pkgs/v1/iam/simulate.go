package iam

import (
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// SimulationInput is the input of the policy simulator.
type SimulationInput struct {
	// Identity is the simulated principal (nil for SimulateCustomPolicy).
	Identity *iampolicy.Identity
	// Policies are additional identity-based policy documents.
	Policies []string
	// Boundaries are permissions boundary documents.
	Boundaries []string
	// ResourcePolicy is an optional resource-based policy document.
	ResourcePolicy string
	// CallerArn is the simulated caller for resource policies.
	CallerArn string
	Actions   []string
	Resources []string
	Context   iampolicy.Context
}

// SimulationResult is the result for one action and resource.
type SimulationResult struct {
	Action   string
	Resource string
	Decision string
	Matched  []string
}

// Simulate evaluates actions against policies without performing them
// (SimulatePrincipalPolicy / SimulateCustomPolicy).
func (e *Engine) Simulate(in SimulationInput) ([]SimulationResult, error) {
	var pol iampolicy.Policies
	caller := iampolicy.Caller{ARN: in.CallerArn, Account: e.opts.AccountID}
	ctx := iampolicy.Context{}
	if in.Identity != nil {
		var err error
		if pol, err = in.Identity.Compile(); err != nil {
			return nil, errMalformedPolicy(err.Error())
		}
		caller = in.Identity.Caller()
		ctx = in.Identity.GlobalContext()
	}
	for _, doc := range in.Policies {
		d, err := iampolicy.Parse(doc, iampolicy.IdentityPolicy)
		if err != nil {
			return nil, errMalformedPolicy(err.Error())
		}
		pol.Identity = append(pol.Identity, d)
	}
	for _, doc := range in.Boundaries {
		d, err := iampolicy.Parse(doc, iampolicy.IdentityPolicy)
		if err != nil {
			return nil, errMalformedPolicy(err.Error())
		}
		pol.Boundary = d
	}
	if in.ResourcePolicy != "" {
		d, err := parseResourcePolicy(in.ResourcePolicy)
		if err != nil {
			return nil, err
		}
		pol.Resource = d
	}
	for k, v := range in.Context {
		ctx[k] = v
	}
	if len(in.Actions) == 0 {
		return nil, errInvalidInput("ActionNames is required")
	}
	resources := in.Resources
	if len(resources) == 0 {
		resources = []string{"*"}
	}
	var out []SimulationResult
	for _, action := range in.Actions {
		for _, resource := range resources {
			res := iampolicy.Evaluate(iampolicy.Request{
				Principal: caller, Action: action, Resource: resource, Context: ctx,
				ResourceAccount: e.opts.AccountID,
			}, pol)
			out = append(out, SimulationResult{Action: action, Resource: resource, Decision: res.Decision, Matched: res.Matched})
		}
	}
	return out, nil
}

// AccountSummary returns the entity counts and quotas of GetAccountSummary.
func (e *Engine) AccountSummary() (map[string]int, error) {
	out := map[string]int{
		"UsersQuota": 5000, "InstanceProfilesQuota": 1000, "GroupsQuota": 300, "RolesQuota": 1000, "PoliciesQuota": 1500,
		"AccessKeysPerUserQuota": MaxAccessKeysPerUser, "GroupsPerUserQuota": MaxGroupsPerUser,
		"AttachedPoliciesPerUserQuota": MaxAttachedPolicies, "AttachedPoliciesPerGroupQuota": MaxAttachedPolicies,
		"AttachedPoliciesPerRoleQuota": MaxAttachedPolicies, "PolicyVersionsInUseQuota": 10000,
		"VersionsPerPolicyQuota": MaxPolicyVersions, "PolicySizeQuota": iampolicy.MaxDocumentSize,
		"AccountMFAEnabled": 0, "MFADevices": 0, "MFADevicesInUse": 0, "ServerCertificates": 0,
	}
	err := e.store.View(func(r kv.Reader) error {
		users, err := kv.ListJSON[*User](r, bucketUsers, "")
		if err != nil {
			return err
		}
		groups, err := kv.ListJSON[*Group](r, bucketGroups, "")
		if err != nil {
			return err
		}
		roles, err := kv.ListJSON[*Role](r, bucketRoles, "")
		if err != nil {
			return err
		}
		policies, err := kv.ListJSON[*ManagedPolicy](r, bucketPolicies, "")
		if err != nil {
			return err
		}
		profiles, err := kv.ListJSON[*InstanceProfile](r, bucketInstanceProfiles, "")
		if err != nil {
			return err
		}
		versions := 0
		for _, p := range policies {
			versions += len(p.Versions)
		}
		keys := 0
		if e.opts.RootCredentials != nil {
			if creds, err := e.opts.RootCredentials.List(); err == nil {
				keys = len(creds)
			}
		}
		out["Users"], out["Groups"], out["Roles"], out["Policies"] = len(users), len(groups), len(roles), len(policies)
		out["PolicyVersionsInUse"] = versions
		out["InstanceProfiles"] = len(profiles)
		out["AccountAccessKeysPresent"] = min(keys, 1)
		return nil
	})
	return out, err
}
