package flags

import (
	"context"
	"sort"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
)

// ---------------------------------------------------------------------------
// Applications
// ---------------------------------------------------------------------------

// CreateApplication creates an application.
func (e *Engine) CreateApplication(ctx context.Context, name, description string, tags map[string]string) (*Application, error) {
	if err := validateName(name); err != nil {
		return nil, err
	}
	if err := validateDescription(description); err != nil {
		return nil, err
	}
	app := &Application{Id: newID(), Name: name, Description: description}
	err := e.store.Update(func(tx kv.Tx) error {
		if err := kv.PutJSON(tx, bucketApps, app.Id, app); err != nil {
			return err
		}
		if err := e.putTags(tx, e.ApplicationArn(app.Id), tags); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "CreateApplication", ResourceType: "Application",
			ResourceID: app.Id, ApplicationId: app.Id, Summary: auditf("created application %q", name)})
	})
	if err != nil {
		return nil, err
	}
	return app, nil
}

// GetApplication returns an application by ID.
func (e *Engine) GetApplication(appID string) (*Application, error) {
	var app Application
	err := e.store.View(func(r kv.Reader) error { return getApp(r, appID, &app) })
	if err != nil {
		return nil, err
	}
	return &app, nil
}

func getApp(r kv.Reader, appID string, out *Application) error {
	if err := kv.GetJSON(r, bucketApps, appID, out); err != nil {
		if err == kv.ErrNotFound {
			return notFound("Application", "Application %s not found", appID)
		}
		return err
	}
	return nil
}

// ListApplications lists applications sorted by name.
func (e *Engine) ListApplications(maxResults int, nextToken string) (Page[Application], error) {
	var apps []Application
	err := e.store.View(func(r kv.Reader) error {
		var err error
		apps, err = kv.ListJSON[Application](r, bucketApps, "")
		return err
	})
	if err != nil {
		return Page[Application]{}, err
	}
	sort.Slice(apps, func(i, j int) bool { return lessByName(apps[i].Name, apps[j].Name, apps[i].Id, apps[j].Id) })
	return paginate(apps, maxResults, nextToken)
}

// UpdateApplication changes an application's name and/or description.
func (e *Engine) UpdateApplication(ctx context.Context, appID string, name, description *string) (*Application, error) {
	var app Application
	err := e.store.Update(func(tx kv.Tx) error {
		if err := getApp(tx, appID, &app); err != nil {
			return err
		}
		if name != nil {
			if err := validateName(*name); err != nil {
				return err
			}
			app.Name = *name
		}
		if description != nil {
			if err := validateDescription(*description); err != nil {
				return err
			}
			app.Description = *description
		}
		if err := kv.PutJSON(tx, bucketApps, appID, app); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "UpdateApplication", ResourceType: "Application",
			ResourceID: appID, ApplicationId: appID, Summary: auditf("updated application %q", app.Name)})
	})
	if err != nil {
		return nil, err
	}
	return &app, nil
}

// DeleteApplication deletes an application. It must not have environments
// or configuration profiles left.
func (e *Engine) DeleteApplication(ctx context.Context, appID string) error {
	return e.store.Update(func(tx kv.Tx) error {
		var app Application
		if err := getApp(tx, appID, &app); err != nil {
			return err
		}
		if envs, err := tx.List(bucketEnvs, appID+"/"); err != nil {
			return err
		} else if len(envs) > 0 {
			return conflict("Application %s still has environments; delete them first", appID)
		}
		if profiles, err := tx.List(bucketProfiles, appID+"/"); err != nil {
			return err
		} else if len(profiles) > 0 {
			return conflict("Application %s still has configuration profiles; delete them first", appID)
		}
		if err := tx.Delete(bucketApps, appID); err != nil {
			return err
		}
		if err := tx.Delete(bucketTags, e.ApplicationArn(appID)); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "DeleteApplication", ResourceType: "Application",
			ResourceID: appID, ApplicationId: appID, Summary: auditf("deleted application %q", app.Name)})
	})
}

// ResolveApplication finds an application by ID or name (AppConfigData and
// the extension API accept either).
func (e *Engine) ResolveApplication(r kv.Reader, idOrName string) (*Application, error) {
	var app Application
	if err := getApp(r, idOrName, &app); err == nil {
		return &app, nil
	} else if !IsNotFound(err) {
		return nil, err
	}
	apps, err := kv.ListJSON[Application](r, bucketApps, "")
	if err != nil {
		return nil, err
	}
	for _, a := range apps {
		if a.Name == idOrName {
			return &a, nil
		}
	}
	return nil, notFound("Application", "Application %s not found", idOrName)
}

// ---------------------------------------------------------------------------
// Environments
// ---------------------------------------------------------------------------

// CreateEnvironment creates an environment in an application.
func (e *Engine) CreateEnvironment(ctx context.Context, appID, name, description string, monitors []Monitor, tags map[string]string) (*Environment, error) {
	if err := validateName(name); err != nil {
		return nil, err
	}
	if err := validateDescription(description); err != nil {
		return nil, err
	}
	env := &Environment{ApplicationId: appID, Id: newID(), Name: name, Description: description,
		State: EnvReadyForDeployment, Monitors: monitors}
	err := e.store.Update(func(tx kv.Tx) error {
		var app Application
		if err := getApp(tx, appID, &app); err != nil {
			return err
		}
		if err := kv.PutJSON(tx, bucketEnvs, key(appID, env.Id), env); err != nil {
			return err
		}
		if err := e.putTags(tx, e.EnvironmentArn(appID, env.Id), tags); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "CreateEnvironment", ResourceType: "Environment",
			ResourceID: env.Id, ApplicationId: appID, Summary: auditf("created environment %q", name)})
	})
	if err != nil {
		return nil, err
	}
	return env, nil
}

func getEnv(r kv.Reader, appID, envID string, out *Environment) error {
	if err := kv.GetJSON(r, bucketEnvs, key(appID, envID), out); err != nil {
		if err == kv.ErrNotFound {
			var app Application
			if err := getApp(r, appID, &app); err != nil {
				return err
			}
			return notFound("Environment", "Environment %s not found", envID)
		}
		return err
	}
	return nil
}

// GetEnvironment returns an environment.
func (e *Engine) GetEnvironment(appID, envID string) (*Environment, error) {
	var env Environment
	if err := e.store.View(func(r kv.Reader) error { return getEnv(r, appID, envID, &env) }); err != nil {
		return nil, err
	}
	return &env, nil
}

// ListEnvironments lists an application's environments sorted by name.
func (e *Engine) ListEnvironments(appID string, maxResults int, nextToken string) (Page[Environment], error) {
	var envs []Environment
	err := e.store.View(func(r kv.Reader) error {
		var app Application
		if err := getApp(r, appID, &app); err != nil {
			return err
		}
		var err error
		envs, err = kv.ListJSON[Environment](r, bucketEnvs, appID+"/")
		return err
	})
	if err != nil {
		return Page[Environment]{}, err
	}
	sort.Slice(envs, func(i, j int) bool { return lessByName(envs[i].Name, envs[j].Name, envs[i].Id, envs[j].Id) })
	return paginate(envs, maxResults, nextToken)
}

// UpdateEnvironment changes an environment's name, description or monitors.
func (e *Engine) UpdateEnvironment(ctx context.Context, appID, envID string, name, description *string, monitors []Monitor) (*Environment, error) {
	var env Environment
	err := e.store.Update(func(tx kv.Tx) error {
		if err := getEnv(tx, appID, envID, &env); err != nil {
			return err
		}
		if name != nil {
			if err := validateName(*name); err != nil {
				return err
			}
			env.Name = *name
		}
		if description != nil {
			if err := validateDescription(*description); err != nil {
				return err
			}
			env.Description = *description
		}
		if monitors != nil {
			env.Monitors = monitors
		}
		if err := kv.PutJSON(tx, bucketEnvs, key(appID, envID), env); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "UpdateEnvironment", ResourceType: "Environment",
			ResourceID: envID, ApplicationId: appID, Summary: auditf("updated environment %q", env.Name)})
	})
	if err != nil {
		return nil, err
	}
	return &env, nil
}

// DeleteEnvironment deletes an environment. Environments with a deployment
// in progress cannot be deleted.
func (e *Engine) DeleteEnvironment(ctx context.Context, appID, envID string) error {
	return e.store.Update(func(tx kv.Tx) error {
		var env Environment
		if err := getEnv(tx, appID, envID, &env); err != nil {
			return err
		}
		if env.State == EnvDeploying {
			return conflict("Environment %s has a deployment in progress", envID)
		}
		for _, b := range []string{bucketDeployments, bucketActive} {
			entries, err := tx.List(b, key(appID, envID)+"/")
			if err != nil {
				return err
			}
			for _, en := range entries {
				if err := tx.Delete(b, en.Key); err != nil {
					return err
				}
			}
		}
		if err := tx.Delete(bucketEnvs, key(appID, envID)); err != nil {
			return err
		}
		if err := tx.Delete(bucketTags, e.EnvironmentArn(appID, envID)); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "DeleteEnvironment", ResourceType: "Environment",
			ResourceID: envID, ApplicationId: appID, Summary: auditf("deleted environment %q", env.Name)})
	})
}

// ResolveEnvironment finds an environment by ID or name.
func (e *Engine) ResolveEnvironment(r kv.Reader, appID, idOrName string) (*Environment, error) {
	var env Environment
	if err := kv.GetJSON(r, bucketEnvs, key(appID, idOrName), &env); err == nil {
		return &env, nil
	} else if err != kv.ErrNotFound {
		return nil, err
	}
	envs, err := kv.ListJSON[Environment](r, bucketEnvs, appID+"/")
	if err != nil {
		return nil, err
	}
	for _, en := range envs {
		if en.Name == idOrName {
			return &en, nil
		}
	}
	return nil, notFound("Environment", "Environment %s not found", idOrName)
}

// ---------------------------------------------------------------------------
// Configuration profiles
// ---------------------------------------------------------------------------

// CreateProfileInput are the parameters of CreateConfigurationProfile.
type CreateProfileInput struct {
	Name             string
	Description      string
	LocationUri      string
	RetrievalRoleArn string
	Validators       []Validator
	Type             string
	KmsKeyIdentifier string
	Tags             map[string]string
}

func validateValidators(validators []Validator) error {
	if len(validators) > 2 {
		return badRequest("A configuration profile can have at most 2 validators")
	}
	for _, v := range validators {
		switch v.Type {
		case "JSON_SCHEMA":
			if err := schema.CheckJSONSchema(v.Content); err != nil {
				return badRequest("%v", err)
			}
		case "LAMBDA":
			return badRequest("LAMBDA validators are not supported by OpenFlags")
		default:
			return badRequest("Validator Type must be JSON_SCHEMA or LAMBDA")
		}
	}
	return nil
}

// CreateConfigurationProfile creates a configuration profile. Only hosted
// profiles (LocationUri "hosted") are supported.
func (e *Engine) CreateConfigurationProfile(ctx context.Context, appID string, in CreateProfileInput) (*ConfigurationProfile, error) {
	if err := validateName(in.Name); err != nil {
		return nil, err
	}
	if err := validateDescription(in.Description); err != nil {
		return nil, err
	}
	if in.LocationUri != LocationHosted {
		return nil, badRequest("Only hosted configurations are supported by OpenFlags (LocationUri must be %q)", LocationHosted)
	}
	if in.Type == "" {
		in.Type = schema.ProfileTypeFreeform
	}
	if in.Type != schema.ProfileTypeFreeform && in.Type != schema.ProfileTypeFeatureFlags {
		return nil, badRequest("Type must be %s or %s", schema.ProfileTypeFreeform, schema.ProfileTypeFeatureFlags)
	}
	if err := validateValidators(in.Validators); err != nil {
		return nil, err
	}
	p := &ConfigurationProfile{
		ApplicationId: appID, Id: newID(), Name: in.Name, Description: in.Description,
		LocationUri: in.LocationUri, RetrievalRoleArn: in.RetrievalRoleArn, Validators: in.Validators,
		Type: in.Type, KmsKeyIdentifier: in.KmsKeyIdentifier,
	}
	err := e.store.Update(func(tx kv.Tx) error {
		var app Application
		if err := getApp(tx, appID, &app); err != nil {
			return err
		}
		if err := kv.PutJSON(tx, bucketProfiles, key(appID, p.Id), p); err != nil {
			return err
		}
		if err := e.putTags(tx, e.ProfileArn(appID, p.Id), in.Tags); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "CreateConfigurationProfile", ResourceType: "ConfigurationProfile",
			ResourceID: p.Id, ApplicationId: appID, Summary: auditf("created %s profile %q", p.Type, p.Name)})
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

func getProfile(r kv.Reader, appID, profileID string, out *ConfigurationProfile) error {
	if err := kv.GetJSON(r, bucketProfiles, key(appID, profileID), out); err != nil {
		if err == kv.ErrNotFound {
			var app Application
			if err := getApp(r, appID, &app); err != nil {
				return err
			}
			return notFound("ConfigurationProfile", "ConfigurationProfile %s not found", profileID)
		}
		return err
	}
	return nil
}

// GetConfigurationProfile returns a configuration profile.
func (e *Engine) GetConfigurationProfile(appID, profileID string) (*ConfigurationProfile, error) {
	var p ConfigurationProfile
	if err := e.store.View(func(r kv.Reader) error { return getProfile(r, appID, profileID, &p) }); err != nil {
		return nil, err
	}
	return &p, nil
}

// ListConfigurationProfiles lists profiles, optionally filtered by type.
func (e *Engine) ListConfigurationProfiles(appID, profileType string, maxResults int, nextToken string) (Page[ConfigurationProfile], error) {
	var profiles []ConfigurationProfile
	err := e.store.View(func(r kv.Reader) error {
		var app Application
		if err := getApp(r, appID, &app); err != nil {
			return err
		}
		all, err := kv.ListJSON[ConfigurationProfile](r, bucketProfiles, appID+"/")
		if err != nil {
			return err
		}
		for _, p := range all {
			if profileType == "" || p.Type == profileType {
				profiles = append(profiles, p)
			}
		}
		return nil
	})
	if err != nil {
		return Page[ConfigurationProfile]{}, err
	}
	sort.Slice(profiles, func(i, j int) bool {
		return lessByName(profiles[i].Name, profiles[j].Name, profiles[i].Id, profiles[j].Id)
	})
	return paginate(profiles, maxResults, nextToken)
}

// UpdateProfileInput are the parameters of UpdateConfigurationProfile.
type UpdateProfileInput struct {
	Name             *string
	Description      *string
	RetrievalRoleArn *string
	Validators       []Validator
	KmsKeyIdentifier *string
}

// UpdateConfigurationProfile updates a configuration profile.
func (e *Engine) UpdateConfigurationProfile(ctx context.Context, appID, profileID string, in UpdateProfileInput) (*ConfigurationProfile, error) {
	var p ConfigurationProfile
	err := e.store.Update(func(tx kv.Tx) error {
		if err := getProfile(tx, appID, profileID, &p); err != nil {
			return err
		}
		if in.Name != nil {
			if err := validateName(*in.Name); err != nil {
				return err
			}
			p.Name = *in.Name
		}
		if in.Description != nil {
			if err := validateDescription(*in.Description); err != nil {
				return err
			}
			p.Description = *in.Description
		}
		if in.RetrievalRoleArn != nil {
			p.RetrievalRoleArn = *in.RetrievalRoleArn
		}
		if in.KmsKeyIdentifier != nil {
			p.KmsKeyIdentifier = *in.KmsKeyIdentifier
		}
		if in.Validators != nil {
			if err := validateValidators(in.Validators); err != nil {
				return err
			}
			p.Validators = in.Validators
		}
		if err := kv.PutJSON(tx, bucketProfiles, key(appID, profileID), p); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "UpdateConfigurationProfile", ResourceType: "ConfigurationProfile",
			ResourceID: profileID, ApplicationId: appID, Summary: auditf("updated profile %q", p.Name)})
	})
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// DeleteConfigurationProfile deletes a profile. Its hosted versions must be
// deleted first, like AppConfig.
func (e *Engine) DeleteConfigurationProfile(ctx context.Context, appID, profileID string) error {
	return e.store.Update(func(tx kv.Tx) error {
		var p ConfigurationProfile
		if err := getProfile(tx, appID, profileID, &p); err != nil {
			return err
		}
		versions, err := tx.List(bucketVersions, key(appID, profileID)+"/")
		if err != nil {
			return err
		}
		if len(versions) > 0 {
			return conflict("ConfigurationProfile %s still has hosted configuration versions; delete them first", profileID)
		}
		retired, err := tx.List(bucketRetired, key(appID, profileID)+"/")
		if err != nil {
			return err
		}
		for _, r := range retired {
			if err := tx.Delete(bucketRetired, r.Key); err != nil {
				return err
			}
		}
		active, err := tx.List(bucketActive, appID+"/")
		if err != nil {
			return err
		}
		for _, a := range active {
			if strings.HasSuffix(a.Key, "/"+profileID) {
				if err := tx.Delete(bucketActive, a.Key); err != nil {
					return err
				}
			}
		}
		if err := tx.Delete(bucketProfiles, key(appID, profileID)); err != nil {
			return err
		}
		if err := tx.Delete(bucketTags, e.ProfileArn(appID, profileID)); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "DeleteConfigurationProfile", ResourceType: "ConfigurationProfile",
			ResourceID: profileID, ApplicationId: appID, Summary: auditf("deleted profile %q", p.Name)})
	})
}

// ResolveProfile finds a configuration profile by ID or name.
func (e *Engine) ResolveProfile(r kv.Reader, appID, idOrName string) (*ConfigurationProfile, error) {
	var p ConfigurationProfile
	if err := kv.GetJSON(r, bucketProfiles, key(appID, idOrName), &p); err == nil {
		return &p, nil
	} else if err != kv.ErrNotFound {
		return nil, err
	}
	profiles, err := kv.ListJSON[ConfigurationProfile](r, bucketProfiles, appID+"/")
	if err != nil {
		return nil, err
	}
	for _, pr := range profiles {
		if pr.Name == idOrName {
			return &pr, nil
		}
	}
	return nil, notFound("ConfigurationProfile", "ConfigurationProfile %s not found", idOrName)
}

// Target identifies a profile deployed in an environment.
type Target struct {
	Application *Application
	Environment *Environment
	Profile     *ConfigurationProfile
}

// ResolveTarget resolves application, environment and profile identifiers
// (IDs or names).
func (e *Engine) ResolveTarget(app, env, profile string) (*Target, error) {
	var t Target
	err := e.store.View(func(r kv.Reader) error {
		var err error
		if t.Application, err = e.ResolveApplication(r, app); err != nil {
			return err
		}
		if t.Environment, err = e.ResolveEnvironment(r, t.Application.Id, env); err != nil {
			return err
		}
		t.Profile, err = e.ResolveProfile(r, t.Application.Id, profile)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ---------------------------------------------------------------------------
// Tags
// ---------------------------------------------------------------------------

func (e *Engine) putTags(tx kv.Tx, arn string, tags map[string]string) error {
	if len(tags) == 0 {
		return nil
	}
	if len(tags) > 50 {
		return badRequest("A resource can have at most 50 tags")
	}
	existing := map[string]string{}
	if err := kv.GetJSON(tx, bucketTags, arn, &existing); err != nil && err != kv.ErrNotFound {
		return err
	}
	for k, v := range tags {
		if k == "" || len(k) > 128 || len(v) > 256 {
			return badRequest("Tag keys must be 1-128 characters and values at most 256 characters")
		}
		existing[k] = v
	}
	if len(existing) > 50 {
		return badRequest("A resource can have at most 50 tags")
	}
	return kv.PutJSON(tx, bucketTags, arn, existing)
}

// CanonicalArn fills in the account of an ARN without one
// (arn:aws:appconfig:<region>::...), which the AWS SDKs and Terraform build
// when they do not know the account ID (skip_requesting_account_id).
func (e *Engine) CanonicalArn(arn string) string {
	if rest, ok := strings.CutPrefix(arn, "arn:aws:appconfig:"+e.opts.Region+"::"); ok {
		return "arn:aws:appconfig:" + e.opts.Region + ":" + e.opts.AccountID + ":" + rest
	}
	return arn
}

// resourceExists checks that arn names an existing OpenFlags resource.
func (e *Engine) resourceExists(r kv.Reader, arn string) error {
	prefix := "arn:aws:appconfig:" + e.opts.Region + ":" + e.opts.AccountID + ":"
	if !strings.HasPrefix(arn, prefix) {
		return badRequest("Invalid ResourceArn %s", arn)
	}
	parts := strings.Split(strings.TrimPrefix(arn, prefix), "/")
	switch {
	case len(parts) == 2 && parts[0] == "application":
		var app Application
		return getApp(r, parts[1], &app)
	case len(parts) == 4 && parts[0] == "application" && parts[2] == "environment":
		var env Environment
		return getEnv(r, parts[1], parts[3], &env)
	case len(parts) == 4 && parts[0] == "application" && parts[2] == "configurationprofile":
		var p ConfigurationProfile
		return getProfile(r, parts[1], parts[3], &p)
	case len(parts) == 2 && parts[0] == "deploymentstrategy":
		var s DeploymentStrategy
		return getStrategy(r, parts[1], &s)
	case len(parts) == 6 && parts[0] == "application" && parts[2] == "environment" && parts[4] == "deployment":
		var d Deployment
		return e.getDeployment(r, parts[1], parts[3], parts[5], &d)
	}
	return notFound("Resource", "Resource %s not found", arn)
}

// TagResource adds or replaces tags on a resource.
func (e *Engine) TagResource(ctx context.Context, arn string, tags map[string]string) error {
	arn = e.CanonicalArn(arn)
	if len(tags) == 0 {
		return badRequest("Tags must not be empty")
	}
	return e.store.Update(func(tx kv.Tx) error {
		if err := e.resourceExists(tx, arn); err != nil {
			return err
		}
		return e.putTags(tx, arn, tags)
	})
}

// UntagResource removes tag keys from a resource.
func (e *Engine) UntagResource(ctx context.Context, arn string, keys []string) error {
	arn = e.CanonicalArn(arn)
	return e.store.Update(func(tx kv.Tx) error {
		if err := e.resourceExists(tx, arn); err != nil {
			return err
		}
		existing := map[string]string{}
		if err := kv.GetJSON(tx, bucketTags, arn, &existing); err != nil {
			if err == kv.ErrNotFound {
				return nil
			}
			return err
		}
		for _, k := range keys {
			delete(existing, k)
		}
		return kv.PutJSON(tx, bucketTags, arn, existing)
	})
}

// ListTagsForResource returns a resource's tags.
func (e *Engine) ListTagsForResource(arn string) (map[string]string, error) {
	arn = e.CanonicalArn(arn)
	tags := map[string]string{}
	err := e.store.View(func(r kv.Reader) error {
		if err := e.resourceExists(r, arn); err != nil {
			return err
		}
		if err := kv.GetJSON(r, bucketTags, arn, &tags); err != nil && err != kv.ErrNotFound {
			return err
		}
		return nil
	})
	return tags, err
}

func lessByName(a, b, idA, idB string) bool {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	if la != lb {
		return la < lb
	}
	return idA < idB
}

// ResolveIDs resolves application, environment and profile identifiers (IDs
// or names; empty values are skipped) to IDs, keeping identifiers that do not
// resolve unchanged.
func (e *Engine) ResolveIDs(app, env, profile string) (appID, envID, profileID string) {
	appID, envID, profileID = app, env, profile
	_ = e.store.View(func(r kv.Reader) error {
		if app == "" {
			return nil
		}
		a, err := e.ResolveApplication(r, app)
		if err != nil {
			return nil
		}
		appID = a.Id
		if env != "" {
			if v, err := e.ResolveEnvironment(r, a.Id, env); err == nil {
				envID = v.Id
			}
		}
		if profile != "" {
			if p, err := e.ResolveProfile(r, a.Id, profile); err == nil {
				profileID = p.Id
			}
		}
		return nil
	})
	return appID, envID, profileID
}
