package handlers

import (
	"sort"
	"strconv"

	"github.com/tguidoux/openaws/pkgs/v1/iam"
)

func itoa(i int) string { return strconv.Itoa(i) }

func registerAccessKeys(h *Handler, user func(*Handler, *call) string) {
	reg := func(name string, resource func(*Handler, *call) string, run func(*Handler, *call) (any, error)) {
		h.register("iam", name, resource, run)
	}
	reg("CreateAccessKey", user, func(h *Handler, c *call) (any, error) {
		name := c.userName()
		if name == "" {
			return nil, &iam.Error{Code: "ValidationError", Message: "Root access keys are managed in the OpenIAM web UI, the console or the admin API; specify UserName", Status: 400}
		}
		k, err := h.engine.CreateAccessKey(name)
		if err != nil {
			return nil, err
		}
		return struct {
			AccessKey xmlAccessKey `xml:"AccessKey"`
		}{accessKeyXML(k, true)}, nil
	})
	reg("ListAccessKeys", user, func(h *Handler, c *call) (any, error) {
		name := c.userName()
		if name == "" {
			return struct {
				AccessKeyMetadata []xmlAccessKey `xml:"AccessKeyMetadata>member"`
				paging
			}{nil, paging{}}, nil
		}
		keys, err := h.engine.ListAccessKeys(name)
		if err != nil {
			return nil, err
		}
		out := make([]xmlAccessKey, len(keys))
		for i, k := range keys {
			out[i] = accessKeyXML(k, false)
		}
		return struct {
			AccessKeyMetadata []xmlAccessKey `xml:"AccessKeyMetadata>member"`
			paging
		}{out, paging{}}, nil
	})
	reg("UpdateAccessKey", user, func(h *Handler, c *call) (any, error) {
		if err := required(c, "AccessKeyId", "Status"); err != nil {
			return nil, err
		}
		return nil, h.engine.UpdateAccessKey(c.userName(), c.get("AccessKeyId"), c.get("Status"))
	})
	reg("DeleteAccessKey", user, func(h *Handler, c *call) (any, error) {
		if err := required(c, "AccessKeyId"); err != nil {
			return nil, err
		}
		return nil, h.engine.DeleteAccessKey(c.userName(), c.get("AccessKeyId"))
	})
	reg("GetAccessKeyLastUsed", star, func(h *Handler, c *call) (any, error) {
		k, err := h.engine.AccessKeyLastUsed(c.get("AccessKeyId"))
		if err != nil {
			return nil, err
		}
		type lastUsed struct {
			LastUsedDate string `xml:"LastUsedDate,omitempty"`
			ServiceName  string `xml:"ServiceName"`
			Region       string `xml:"Region"`
		}
		lu := lastUsed{ServiceName: "N/A", Region: "N/A"}
		if k.LastUsedDate != nil {
			lu = lastUsed{LastUsedDate: isoTime(*k.LastUsedDate), ServiceName: k.LastUsedService, Region: k.LastUsedRegion}
		}
		return struct {
			UserName          string   `xml:"UserName"`
			AccessKeyLastUsed lastUsed `xml:"AccessKeyLastUsed"`
		}{k.UserName, lu}, nil
	})
}

func registerAccount(h *Handler) {
	h.register("iam", "GetAccountSummary", star, func(h *Handler, c *call) (any, error) {
		summary, err := h.engine.AccountSummary()
		if err != nil {
			return nil, err
		}
		type entry struct {
			Key   string `xml:"key"`
			Value int    `xml:"value"`
		}
		keys := make([]string, 0, len(summary))
		for k := range summary {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]entry, len(keys))
		for i, k := range keys {
			out[i] = entry{k, summary[k]}
		}
		return struct {
			SummaryMap []entry `xml:"SummaryMap>entry"`
		}{out}, nil
	})
	h.register("iam", "ListAccountAliases", star, func(h *Handler, c *call) (any, error) {
		return struct {
			AccountAliases []string `xml:"AccountAliases>member"`
			paging
		}{[]string{}, paging{}}, nil
	})
}

type xmlCredentials struct {
	AccessKeyID     string `xml:"AccessKeyId"`
	SecretAccessKey string `xml:"SecretAccessKey"`
	SessionToken    string `xml:"SessionToken"`
	Expiration      string `xml:"Expiration"`
}

func credentialsXML(c *iam.Credentials) xmlCredentials {
	return xmlCredentials{AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey, SessionToken: c.SessionToken, Expiration: isoTime(c.Expiration)}
}

// policyArns returns the PolicyArns.member.N.arn session policy ARNs.
func policyArns(c *call) []string {
	var arns []string
	for i := 1; ; i++ {
		v, ok := c.params["PolicyArns.member."+itoa(i)+".arn"]
		if !ok {
			return arns
		}
		arns = append(arns, v[0])
	}
}

func registerSTS(h *Handler) {
	reg := func(name string, resource func(*Handler, *call) string, run func(*Handler, *call) (any, error)) {
		h.register("sts", name, resource, run)
	}
	reg("GetCallerIdentity", nil, func(h *Handler, c *call) (any, error) {
		return struct {
			Arn     string `xml:"Arn"`
			UserID  string `xml:"UserId"`
			Account string `xml:"Account"`
		}{c.caller.ARN, c.caller.UserID, c.caller.Account}, nil
	})
	reg("AssumeRole", nil, func(h *Handler, c *call) (any, error) {
		if err := required(c, "RoleArn", "RoleSessionName"); err != nil {
			return nil, err
		}
		duration, err := c.int("DurationSeconds")
		if err != nil {
			return nil, err
		}
		var arns []string
		for i := 1; ; i++ {
			v, ok := c.params["PolicyArns.member."+itoa(i)+".arn"]
			if !ok {
				break
			}
			arns = append(arns, v[0])
		}
		out, err := h.engine.AssumeRole(c.caller, iam.AssumeRoleInput{
			RoleArn: c.get("RoleArn"), RoleSessionName: c.get("RoleSessionName"), DurationSeconds: duration,
			Policy: c.get("Policy"), PolicyArns: arns, Tags: c.tags("Tags"), SourceIdentity: c.get("SourceIdentity"),
			ExternalID: c.get("ExternalId"),
		}, c.ctx)
		if err != nil {
			return nil, err
		}
		type assumedRoleUser struct {
			AssumedRoleID string `xml:"AssumedRoleId"`
			Arn           string `xml:"Arn"`
		}
		return struct {
			Credentials      xmlCredentials  `xml:"Credentials"`
			AssumedRoleUser  assumedRoleUser `xml:"AssumedRoleUser"`
			PackedPolicySize int             `xml:"PackedPolicySize"`
			SourceIdentity   string          `xml:"SourceIdentity,omitempty"`
		}{credentialsXML(out.Credentials), assumedRoleUser{out.AssumedRoleID, out.AssumedRoleArn}, out.PackedPolicySize, out.SourceIdentity}, nil
	})
	reg("AssumeRoleWithWebIdentity", nil, func(h *Handler, c *call) (any, error) {
		if err := required(c, "RoleArn", "RoleSessionName", "WebIdentityToken"); err != nil {
			return nil, err
		}
		if c.get("ProviderId") != "" {
			return nil, &iam.Error{Code: "InvalidParameterValue", Message: "ProviderId (OAuth 2.0 access tokens) is not supported; use an OpenID Connect ID token", Status: 400}
		}
		duration, err := c.int("DurationSeconds")
		if err != nil {
			return nil, err
		}
		out, err := h.engine.AssumeRoleWithWebIdentity(c.r.Context(), iam.AssumeRoleWithWebIdentityInput{
			RoleArn: c.get("RoleArn"), RoleSessionName: c.get("RoleSessionName"), WebIdentityToken: c.get("WebIdentityToken"),
			DurationSeconds: duration, Policy: c.get("Policy"), PolicyArns: policyArns(c),
		}, c.ctx)
		if err != nil {
			h.log.Warningf("AssumeRoleWithWebIdentity denied for role %s: %s", c.get("RoleArn"), iam.AsError(err).Error())
			return nil, err
		}
		h.log.Infof("AssumeRoleWithWebIdentity: %s assumed %s as %s", out.SubjectFromWebIdentityToken, c.get("RoleArn"), out.AssumedRoleArn)
		type assumedRoleUser struct {
			AssumedRoleID string `xml:"AssumedRoleId"`
			Arn           string `xml:"Arn"`
		}
		return struct {
			Credentials                 xmlCredentials  `xml:"Credentials"`
			SubjectFromWebIdentityToken string          `xml:"SubjectFromWebIdentityToken"`
			AssumedRoleUser             assumedRoleUser `xml:"AssumedRoleUser"`
			PackedPolicySize            int             `xml:"PackedPolicySize"`
			Provider                    string          `xml:"Provider"`
			Audience                    string          `xml:"Audience"`
		}{credentialsXML(out.Credentials), out.SubjectFromWebIdentityToken, assumedRoleUser{out.AssumedRoleID, out.AssumedRoleArn},
			out.PackedPolicySize, out.Provider, out.Audience}, nil
	})
	reg("GetSessionToken", nil, func(h *Handler, c *call) (any, error) {
		duration, err := c.int("DurationSeconds")
		if err != nil {
			return nil, err
		}
		creds, err := h.engine.GetSessionToken(c.caller, duration)
		if err != nil {
			return nil, err
		}
		return struct {
			Credentials xmlCredentials `xml:"Credentials"`
		}{credentialsXML(creds)}, nil
	})
	reg("GetFederationToken", func(h *Handler, c *call) string {
		return "arn:" + h.engine.Partition() + ":sts::" + h.engine.AccountID() + ":federated-user/" + c.get("Name")
	}, func(h *Handler, c *call) (any, error) {
		if err := required(c, "Name"); err != nil {
			return nil, err
		}
		duration, err := c.int("DurationSeconds")
		if err != nil {
			return nil, err
		}
		var arns []string
		for i := 1; ; i++ {
			v, ok := c.params["PolicyArns.member."+itoa(i)+".arn"]
			if !ok {
				break
			}
			arns = append(arns, v[0])
		}
		creds, arn, fid, err := h.engine.GetFederationToken(c.caller, c.get("Name"), c.get("Policy"), arns, duration, c.tags("Tags"))
		if err != nil {
			return nil, err
		}
		type federatedUser struct {
			FederatedUserID string `xml:"FederatedUserId"`
			Arn             string `xml:"Arn"`
		}
		return struct {
			Credentials      xmlCredentials `xml:"Credentials"`
			FederatedUser    federatedUser  `xml:"FederatedUser"`
			PackedPolicySize int            `xml:"PackedPolicySize"`
		}{credentialsXML(creds), federatedUser{fid, arn}, 0}, nil
	})
	reg("GetAccessKeyInfo", star, func(h *Handler, c *call) (any, error) {
		return struct {
			Account string `xml:"Account"`
		}{h.engine.AccountID()}, nil
	})
}
