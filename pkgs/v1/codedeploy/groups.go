package codedeploy

import (
	"sort"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// ---------------------------------------------------------------------------
// Deployment groups
// ---------------------------------------------------------------------------

// GroupInput are the parameters of CreateDeploymentGroup.
type GroupInput struct {
	ApplicationName      string
	DeploymentGroupName  string
	DeploymentConfigName string
	ServiceRoleArn       string
	Description          *string
	EC2TagFilters        []EC2TagFilter
	OnPremisesTags       []TagFilter `json:"OnPremisesInstanceTagFilters"`
	AutoScalingGroups    []AutoScalingGroup
	AlarmConfiguration   *AlarmConfiguration
	TriggerConfiguration *TriggerConfig
	// AutoRollbackConfiguration is the default rollback behavior of the
	// group's deployments.
	AutoRollbackConfiguration *AutoRollbackConfiguration
	// BlueGreenDeploymentConfiguration.DeploymentReadyOption gates deployments
	// behind ContinueDeployment (approval).
	BlueGreenDeploymentConfiguration *BlueGreenDeploymentConfiguration
	// OutdatedInstancesStrategy is UPDATE (default) or IGNORE.
	OutdatedInstancesStrategy string
	TerminationHookEnabled    *bool
	Tags                      Tags
}

// validateOutdatedStrategy checks OutdatedInstancesStrategy ("" is allowed).
func validateOutdatedStrategy(s string) error {
	switch s {
	case "", OutdatedInstancesUpdate, OutdatedInstancesIgnore:
		return nil
	}
	return badRequest("Invalid outdatedInstancesStrategy %s: must be UPDATE or IGNORE", s)
}

// withDefaults fills the fields AWS always returns.
func (g *DeploymentGroup) withDefaults() *DeploymentGroup {
	if g.OutdatedInstancesStrategy == "" {
		g.OutdatedInstancesStrategy = OutdatedInstancesUpdate
	}
	return g
}

// CreateDeploymentGroup creates a deployment group in an application.
func (e *Engine) CreateDeploymentGroup(in GroupInput) (*DeploymentGroup, error) {
	if err := validateName(in.DeploymentGroupName, "deployment group"); err != nil {
		return nil, err
	}
	if in.DeploymentConfigName == "" {
		in.DeploymentConfigName = ConfigAllAtOnce
	}
	group := &DeploymentGroup{
		ApplicationName:      in.ApplicationName,
		DeploymentGroupId:    newID("dg-"),
		DeploymentGroupName:  in.DeploymentGroupName,
		DeploymentConfigName: in.DeploymentConfigName,
		ServiceRoleArn:       in.ServiceRoleArn,
		Description:          deref(in.Description),
		EC2TagFilters:        in.EC2TagFilters,
		OnPremisesTags:       in.OnPremisesTags,
		AutoScalingGroups:    in.AutoScalingGroups,
		AlarmConfiguration:   in.AlarmConfiguration,
		TriggerConfiguration: in.TriggerConfiguration,

		AutoRollbackConfiguration:        in.AutoRollbackConfiguration,
		BlueGreenDeploymentConfiguration: in.BlueGreenDeploymentConfiguration,
		OutdatedInstancesStrategy:        in.OutdatedInstancesStrategy,
		TerminationHookEnabled:           in.TerminationHookEnabled != nil && *in.TerminationHookEnabled,
	}
	group.withDefaults()
	if err := validateReadyOption(in.BlueGreenDeploymentConfiguration); err != nil {
		return nil, err
	}
	if err := validateOutdatedStrategy(in.OutdatedInstancesStrategy); err != nil {
		return nil, err
	}
	err := e.store.Update(func(tx kv.Tx) error {
		if _, err := e.resolveApplication(tx, in.ApplicationName); err != nil {
			return err
		}
		if err := e.groupNameTaken(tx, in.ApplicationName, in.DeploymentGroupName); err != nil {
			return err
		}
		if err := e.configExists(tx, in.DeploymentConfigName); err != nil {
			return err
		}
		if len(in.Tags) > 0 {
			if err := e.putTags(tx, e.GroupArn(in.ApplicationName, in.DeploymentGroupName), in.Tags); err != nil {
				return err
			}
		}
		return kv.PutJSON(tx, bucketGroups, group.DeploymentGroupId, group)
	})
	if err != nil {
		return nil, err
	}
	return group, nil
}

// GetDeploymentGroup returns a deployment group by application and group name.
func (e *Engine) GetDeploymentGroup(appName, groupName string) (*DeploymentGroup, error) {
	var group *DeploymentGroup
	err := e.store.View(func(r kv.Reader) error {
		g, err := e.resolveGroup(r, appName, groupName)
		group = g
		return err
	})
	return group, err
}

// UpdateDeploymentGroup updates a deployment group. Nil fields keep their
// current value; empty non-nil slices replace the stored ones.
func (e *Engine) UpdateDeploymentGroup(appName, groupName string, in *GroupInput) (*DeploymentGroup, error) {
	var group *DeploymentGroup
	err := e.store.Update(func(tx kv.Tx) error {
		g, err := e.resolveGroup(tx, appName, groupName)
		if err != nil {
			return err
		}
		if in != nil {
			if in.DeploymentConfigName != "" {
				if err := e.configExists(tx, in.DeploymentConfigName); err != nil {
					return err
				}
				g.DeploymentConfigName = in.DeploymentConfigName
			}
			if in.ServiceRoleArn != "" {
				g.ServiceRoleArn = in.ServiceRoleArn
			}
			if in.Description != nil {
				g.Description = *in.Description
			}
			if in.EC2TagFilters != nil {
				g.EC2TagFilters = in.EC2TagFilters
			}
			if in.OnPremisesTags != nil {
				g.OnPremisesTags = in.OnPremisesTags
			}
			if in.AutoScalingGroups != nil {
				g.AutoScalingGroups = in.AutoScalingGroups
			}
			if in.AlarmConfiguration != nil {
				g.AlarmConfiguration = in.AlarmConfiguration
			}
			if in.TriggerConfiguration != nil {
				g.TriggerConfiguration = in.TriggerConfiguration
			}
			if in.AutoRollbackConfiguration != nil {
				g.AutoRollbackConfiguration = in.AutoRollbackConfiguration
			}
			if in.OutdatedInstancesStrategy != "" {
				if err := validateOutdatedStrategy(in.OutdatedInstancesStrategy); err != nil {
					return err
				}
				g.OutdatedInstancesStrategy = in.OutdatedInstancesStrategy
			}
			if in.TerminationHookEnabled != nil {
				g.TerminationHookEnabled = *in.TerminationHookEnabled
			}
			if in.BlueGreenDeploymentConfiguration != nil {
				if err := validateReadyOption(in.BlueGreenDeploymentConfiguration); err != nil {
					return err
				}
				g.BlueGreenDeploymentConfiguration = in.BlueGreenDeploymentConfiguration
			}
		}
		group = g
		return kv.PutJSON(tx, bucketGroups, g.DeploymentGroupId, g)
	})
	return group, err
}

// DeleteDeploymentGroup deletes a deployment group and its deployments.
func (e *Engine) DeleteDeploymentGroup(appName, groupName string) error {
	return e.store.Update(func(tx kv.Tx) error {
		g, err := e.resolveGroup(tx, appName, groupName)
		if err != nil {
			return err
		}
		if err := tx.Delete(bucketGroups, g.DeploymentGroupId); err != nil {
			return err
		}
		if err := tx.Delete(bucketTags, e.GroupArn(appName, groupName)); err != nil {
			return err
		}
		deployments, err := kv.ListJSON[Deployment](tx, bucketDeployments, "")
		if err != nil {
			return err
		}
		for _, d := range deployments {
			if d.ApplicationName == appName && d.DeploymentGroupName == groupName {
				if err := tx.Delete(bucketDeployments, d.DeploymentId); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// ListDeploymentGroups lists the deployment groups of an application sorted
// by name.
func (e *Engine) ListDeploymentGroups(appName string) ([]DeploymentGroup, error) {
	var groups []DeploymentGroup
	err := e.store.View(func(r kv.Reader) error {
		if _, err := e.resolveApplication(r, appName); err != nil {
			return err
		}
		all, err := kv.ListJSON[DeploymentGroup](r, bucketGroups, "")
		if err != nil {
			return err
		}
		for _, g := range all {
			if g.ApplicationName == appName {
				groups = append(groups, *g.withDefaults())
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(groups, func(i, j int) bool {
		return strings.ToLower(groups[i].DeploymentGroupName) < strings.ToLower(groups[j].DeploymentGroupName)
	})
	return groups, nil
}

// validateReadyOption checks a deployment group's deploymentReadyOption.
func validateReadyOption(bg *BlueGreenDeploymentConfiguration) error {
	if bg == nil || bg.DeploymentReadyOption == nil {
		return nil
	}
	o := bg.DeploymentReadyOption
	switch o.ActionOnTimeout {
	case ReadyActionContinue, ReadyActionStop:
	default:
		return badRequest("Invalid deploymentReadyOption.actionOnTimeout %q", o.ActionOnTimeout)
	}
	if o.WaitTimeInMinutes < 0 || o.WaitTimeInMinutes > maxReadyWaitMinutes {
		return badRequest("deploymentReadyOption.waitTimeInMinutes must be between 0 and %d", maxReadyWaitMinutes)
	}
	return nil
}

// resolveGroup finds a deployment group by application and group name.
func (e *Engine) resolveGroup(r kv.Reader, appName, groupName string) (*DeploymentGroup, error) {
	if _, err := e.resolveApplication(r, appName); err != nil {
		return nil, err
	}
	groups, err := kv.ListJSON[DeploymentGroup](r, bucketGroups, "")
	if err != nil {
		return nil, err
	}
	for i := range groups {
		if groups[i].ApplicationName == appName && groups[i].DeploymentGroupName == groupName {
			return groups[i].withDefaults(), nil
		}
	}
	return nil, notFound(CodeGroupNotFound, "Deployment group not found: %s", groupName)
}

// groupNameTaken reports a NameConflictException when the application already
// has a deployment group with the name.
func (e *Engine) groupNameTaken(r kv.Reader, appName, groupName string) error {
	groups, err := kv.ListJSON[DeploymentGroup](r, bucketGroups, "")
	if err != nil {
		return err
	}
	for i := range groups {
		if groups[i].ApplicationName == appName && groups[i].DeploymentGroupName == groupName {
			return nameTaken("A deployment group with the name %s already exists for application %s", groupName, appName)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Deployment configurations
// ---------------------------------------------------------------------------

// ConfigInput are the parameters of CreateDeploymentConfig.
type ConfigInput struct {
	DeploymentConfigName string
	Description          *string
	MinimumHealthyHosts  *MinimumHealthyHosts
	ComputePlatform      string
	Tags                 map[string]string
}

// CreateDeploymentConfig creates a custom deployment configuration.
func (e *Engine) CreateDeploymentConfig(in ConfigInput) (*DeploymentConfig, error) {
	if err := validateName(in.DeploymentConfigName, "deployment configuration"); err != nil {
		return nil, err
	}
	if IsPredefinedConfig(in.DeploymentConfigName) {
		return nil, nameTaken("A deployment configuration with the name %s already exists", in.DeploymentConfigName)
	}
	if in.MinimumHealthyHosts == nil {
		return nil, badRequest("minimumHealthyHosts is required")
	}
	if in.ComputePlatform == "" {
		in.ComputePlatform = "Server"
	}
	cfg := &DeploymentConfig{
		DeploymentConfigId:   newID("dc-"),
		DeploymentConfigName: in.DeploymentConfigName,
		Description:          deref(in.Description),
		CreateTime:           NewTime(e.now()),
		ComputePlatform:      in.ComputePlatform,
		MinimumHealthyHosts:  in.MinimumHealthyHosts,
	}
	err := e.store.Update(func(tx kv.Tx) error {
		if err := e.configExists(tx, in.DeploymentConfigName); err == nil {
			return nameTaken("A deployment configuration with the name %s already exists", in.DeploymentConfigName)
		} else if !IsNotFound(err) {
			return err
		}
		return kv.PutJSON(tx, bucketConfigs, cfg.DeploymentConfigName, cfg)
	})
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

// GetDeploymentConfig returns a deployment configuration by name.
func (e *Engine) GetDeploymentConfig(name string) (*DeploymentConfig, error) {
	var cfg *DeploymentConfig
	err := e.store.View(func(r kv.Reader) error {
		c, err := e.resolveConfig(r, name)
		cfg = c
		return err
	})
	return cfg, err
}

// DeleteDeploymentConfig deletes a custom deployment configuration. Built-in
// configurations cannot be deleted.
func (e *Engine) DeleteDeploymentConfig(name string) error {
	if IsPredefinedConfig(name) {
		return badRequest("The deployment configuration %s is a built-in configuration and cannot be deleted", name)
	}
	return e.store.Update(func(tx kv.Tx) error {
		if err := e.configExists(tx, name); err != nil {
			return err
		}
		return tx.Delete(bucketConfigs, name)
	})
}

// ListDeploymentConfigs lists deployment configurations sorted by name.
func (e *Engine) ListDeploymentConfigs() ([]DeploymentConfig, error) {
	var configs []DeploymentConfig
	err := e.store.View(func(r kv.Reader) error {
		var err error
		configs, err = kv.ListJSON[DeploymentConfig](r, bucketConfigs, "")
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(configs, func(i, j int) bool {
		return strings.ToLower(configs[i].DeploymentConfigName) < strings.ToLower(configs[j].DeploymentConfigName)
	})
	return configs, nil
}

// resolveConfig finds a deployment configuration by name.
func (e *Engine) resolveConfig(r kv.Reader, name string) (*DeploymentConfig, error) {
	var cfg DeploymentConfig
	if err := kv.GetJSON(r, bucketConfigs, name, &cfg); err != nil {
		if err == kv.ErrNotFound {
			return nil, notFound(CodeConfigNotFound, "Deployment configuration not found: %s", name)
		}
		return nil, err
	}
	return &cfg, nil
}

// configExists checks that a deployment configuration exists.
func (e *Engine) configExists(r kv.Reader, name string) error {
	_, err := e.resolveConfig(r, name)
	return err
}

// ---------------------------------------------------------------------------
// Instances
// ---------------------------------------------------------------------------

// RegisterInstance registers a managed instance. It returns the instance.
func (e *Engine) RegisterInstance(instanceName string, tags map[string]string) (*Instance, error) {
	if instanceName == "" {
		return nil, badRequest("The instance name is required")
	}
	inst := &Instance{
		InstanceId:   newID("i-"),
		InstanceName: instanceName,
		RegisteredAt: NewTime(e.now()),
		Tags:         tags,
	}
	err := e.store.Update(func(tx kv.Tx) error {
		instances, err := kv.ListJSON[Instance](tx, bucketInstances, "")
		if err != nil {
			return err
		}
		for _, i := range instances {
			if i.InstanceName == instanceName {
				inst = &i
				return nil
			}
		}
		return kv.PutJSON(tx, bucketInstances, inst.InstanceId, inst)
	})
	if err != nil {
		return nil, err
	}
	return inst, nil
}

// ListInstances lists registered instances.
func (e *Engine) ListInstances() ([]Instance, error) {
	var instances []Instance
	err := e.store.View(func(r kv.Reader) error {
		var err error
		instances, err = kv.ListJSON[Instance](r, bucketInstances, "")
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(instances, func(i, j int) bool {
		return strings.ToLower(instances[i].InstanceName) < strings.ToLower(instances[j].InstanceName)
	})
	return instances, nil
}

// DeregisterInstance removes a registered instance.
func (e *Engine) DeregisterInstance(instanceName string) error {
	return e.store.Update(func(tx kv.Tx) error {
		instances, err := kv.ListJSON[Instance](tx, bucketInstances, "")
		if err != nil {
			return err
		}
		for _, i := range instances {
			if i.InstanceName == instanceName {
				return tx.Delete(bucketInstances, i.InstanceId)
			}
		}
		return notFound(CodeInstanceNotFound, "Instance not found: %s", instanceName)
	})
}

// instanceMatchesOnPremises is instanceMatches for on-premises tag filters.
func instanceMatchesOnPremises(inst Instance, filters []TagFilter) bool {
	ec2Filters := make([]EC2TagFilter, 0, len(filters))
	for _, f := range filters {
		ec2Filters = append(ec2Filters, EC2TagFilter{Key: f.Key, Value: f.Value, Type: f.Type})
	}
	return instanceMatches(inst, ec2Filters)
}

// groupInstances returns the instances selected by a deployment group's tag
// filters (EC2 tag filters and on-premises tag filters, OR-combined). When the
// group selects nothing, a single simulated instance is returned so
// deployments always have a target.
func (e *Engine) groupInstances(r kv.Reader, group *DeploymentGroup) []Instance {
	instances, err := kv.ListJSON[Instance](r, bucketInstances, "")
	if err != nil {
		return nil
	}
	var out []Instance
	for _, inst := range instances {
		if instanceMatches(inst, group.EC2TagFilters) || instanceMatchesOnPremises(inst, group.OnPremisesTags) {
			out = append(out, inst)
		}
	}
	if len(out) == 0 {
		out = []Instance{{InstanceId: "simulated-" + group.DeploymentGroupId, InstanceName: "simulated"}}
	}
	return out
}

// instanceMatches reports whether an instance matches one of the tag filters
// (KEY_AND_VALUE, KEY_ONLY or any filter with an empty type). An empty filter
// list matches every instance.
func instanceMatches(inst Instance, filters []EC2TagFilter) bool {
	if len(filters) == 0 {
		return true
	}
	for _, f := range filters {
		switch f.Type {
		case "KEY_AND_VALUE":
			if v, ok := inst.Tags[f.Key]; ok && v == f.Value {
				return true
			}
		case "KEY_ONLY":
			if _, ok := inst.Tags[f.Key]; ok {
				return true
			}
		default:
			if f.Key == "" {
				return true
			}
			if v, ok := inst.Tags[f.Key]; ok && (f.Value == "" || v == f.Value) {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Tags
// ---------------------------------------------------------------------------

// TagResource adds or replaces tags on a resource.
func (e *Engine) TagResource(arn string, tags map[string]string) error {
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
func (e *Engine) UntagResource(arn string, keys []string) error {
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

func (e *Engine) putTags(tx kv.Tx, arn string, tags map[string]string) error {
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

// CanonicalArn fills in a missing account and rewrites the AWS deployment group ARN form
// (deploymentgroup:<app>/<group>, what the AWS SDKs and Terraform build) to
// the OpenCodeDeploy form (application:<app>:deploymentgroup:<group>).
// Other ARNs are returned unchanged.
func (e *Engine) CanonicalArn(arn string) string {
	// The SDKs and Terraform leave the account out when they do not know it
	// (skip_requesting_account_id): use the configured account.
	if rest, ok := strings.CutPrefix(arn, "arn:aws:codedeploy:"+e.opts.Region+"::"); ok {
		arn = "arn:aws:codedeploy:" + e.opts.Region + ":" + e.opts.AccountID + ":" + rest
	}
	prefix := "arn:aws:codedeploy:" + e.opts.Region + ":" + e.opts.AccountID + ":deploymentgroup:"
	ref, ok := strings.CutPrefix(arn, prefix)
	if !ok {
		return arn
	}
	app, group, ok := strings.Cut(ref, "/")
	if !ok || app == "" || group == "" {
		return arn
	}
	return e.GroupArn(app, group)
}

// resourceExists checks that arn names an existing OpenCodeDeploy resource.
// Deployment group ARNs are application:<app>:deploymentgroup:<group>.
func (e *Engine) resourceExists(r kv.Reader, arn string) error {
	prefix := "arn:aws:codedeploy:" + e.opts.Region + ":" + e.opts.AccountID + ":"
	if !strings.HasPrefix(arn, prefix) {
		return badRequest("Invalid ResourceArn %s", arn)
	}
	rest := strings.TrimPrefix(arn, prefix)
	if ref, ok := strings.CutPrefix(rest, "application:"); ok {
		if app, group, ok := strings.Cut(ref, ":deploymentgroup:"); ok {
			if _, err := e.resolveGroup(r, app, group); err != nil {
				return err
			}
			return nil
		}
		if _, err := e.resolveApplication(r, ref); err != nil {
			return err
		}
		return nil
	}
	if cfg, ok := strings.CutPrefix(rest, "deploymentconfig:"); ok {
		if _, err := e.resolveConfig(r, cfg); err != nil {
			return err
		}
		return nil
	}
	return notFound(CodeNotFound, "Resource %s not found", arn)
}
