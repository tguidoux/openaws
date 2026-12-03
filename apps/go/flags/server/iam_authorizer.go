package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/apps/go/flags/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/flags"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
)

// flagsResourceMapper describes OpenFlags requests for OpenIAM. AppConfig
// and AppConfigData operations are authorized as "appconfig:<Action>" on the
// AppConfig resource ARNs (application, environment, configurationprofile,
// hostedconfigurationversion, deploymentstrategy, deployment and
// application/<a>/environment/<e>/configuration/<p> for configuration
// retrieval), with the resource tags as aws:ResourceTag/<key>. Extension
// operations (/openflags/v1/) are "appconfig:<Operation>" without the
// "OpenFlags." prefix (appconfig:PutFlag, appconfig:Publish, ...).
func flagsResourceMapper(handler *handlers.Handler, engine *flags.Engine) iamauth.Mapper {
	return func(r *http.Request, body []byte) (*iamauth.Target, error) {
		op := handler.Operation(r)
		if op == nil {
			return nil, nil
		}
		action := strings.TrimPrefix(op.Action, "OpenFlags.")
		t := &iamauth.Target{Action: action}
		var arns []string
		path := func(names ...string) string {
			for _, n := range names {
				if v := op.Path[n]; v != "" {
					return v
				}
			}
			return ""
		}
		app, env, profile := path("ApplicationId", "Application", "app"), path("EnvironmentId", "Environment", "env"),
			path("ConfigurationProfileId", "Configuration", "profile")
		var in struct {
			ApplicationIdentifier          string
			EnvironmentIdentifier          string
			ConfigurationProfileIdentifier string
			ConfigurationProfileId         string
			DeploymentStrategyId           string
			Tags                           map[string]string
		}
		_ = json.Unmarshal(body, &in)

		switch {
		case action == "StartConfigurationSession":
			app, env, profile = engine.ResolveIDs(in.ApplicationIdentifier, in.EnvironmentIdentifier, in.ConfigurationProfileIdentifier)
			arns = append(arns, engine.EnvironmentArn(app, env)+"/configuration/"+profile)
		case action == "GetLatestConfiguration":
			a, e, p, err := engine.ConfigurationTokenTarget(r.URL.Query().Get("configuration_token"))
			if err != nil {
				// The handler rejects the invalid token.
				return nil, nil
			}
			arns = append(arns, engine.EnvironmentArn(a, e)+"/configuration/"+p)
		case action == "GetConfiguration" || action == "Publish":
			app, env, profile = engine.ResolveIDs(app, env, profile)
			arns = append(arns, engine.EnvironmentArn(app, env)+"/configuration/"+profile)
		case action == "StartDeployment":
			arns = append(arns, engine.EnvironmentArn(app, env), engine.ProfileArn(app, in.ConfigurationProfileId))
			if in.DeploymentStrategyId != "" {
				arns = append(arns, engine.StrategyArn(in.DeploymentStrategyId))
			}
		case op.Path["ResourceArn"] != "":
			arns = append(arns, engine.CanonicalArn(op.Path["ResourceArn"]))
		case op.Path["DeploymentStrategyId"] != "":
			arns = append(arns, engine.StrategyArn(op.Path["DeploymentStrategyId"]))
		case op.Path["DeploymentNumber"] != "":
			arns = append(arns, engine.EnvironmentArn(app, env)+"/deployment/"+op.Path["DeploymentNumber"])
		case op.Path["VersionNumber"] != "":
			arns = append(arns, engine.ProfileArn(app, profile)+"/hostedconfigurationversion/"+op.Path["VersionNumber"])
		case profile != "":
			app, _, profile = engine.ResolveIDs(app, "", profile)
			arns = append(arns, engine.ProfileArn(app, profile))
		case env != "":
			arns = append(arns, engine.EnvironmentArn(app, env))
		case app != "":
			app, _, _ = engine.ResolveIDs(app, "", "")
			arns = append(arns, engine.ApplicationArn(app))
		}
		for _, arn := range arns {
			res := iamauth.Resource{ARN: arn}
			if tags, err := engine.ListTagsForResource(arn); err == nil && len(tags) > 0 {
				res.Tags = tags
			}
			t.Resources = append(t.Resources, res)
		}
		t.Context = iamauth.RequestTags(in.Tags)
		return t, nil
	}
}
