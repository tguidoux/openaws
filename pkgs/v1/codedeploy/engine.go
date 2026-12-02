// Package codedeploy is the OpenCodeDeploy domain engine: applications,
// deployment groups, deployment configurations, revisions, deployments with
// per-instance lifecycle event logs, and the batch rollback model of AWS
// CodeDeploy.
//
// Everything is persisted in the shared kv store (pkgs/v1/common/kv), so
// OpenCodeDeploy runs on memory, SQLite, Badger or PostgreSQL. Wire-protocol
// concerns live in apps/go/codedeploy/server.
package codedeploy

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// kv buckets.
const (
	bucketApps        = "codedeploy.apps"
	bucketGroups      = "codedeploy.groups"
	bucketConfigs     = "codedeploy.configs"
	bucketRevisions   = "codedeploy.revisions"
	bucketDeployments = "codedeploy.deployments"
	// bucketActive indexes the Ready / InProgress deployment IDs (Tick).
	bucketActive    = "codedeploy.deployments.active"
	bucketInstances = "codedeploy.instances"
	bucketTags      = "codedeploy.tags"
	bucketCounters  = "codedeploy.counters"
)

// Default deployment configuration names (the CodeDeploy built-ins).
const (
	ConfigAllAtOnce          = "CodeDeployDefault.AllAtOnce"
	ConfigHalfAtATime        = "CodeDeployDefault.HalfAtATime"
	ConfigOneAtATime         = "CodeDeployDefault.OneAtATime"
	ConfigAllAtOnceTraffic   = "CodeDeployDefault.AllAtOnceTraffic"
	ConfigHalfAtATimeTraffic = "CodeDeployDefault.HalfAtATimeTraffic"
	ConfigOneAtATimeTraffic  = "CodeDeployDefault.OneAtATimeTraffic"
)

// Options configures an Engine.
type Options struct {
	// Region and AccountID are used in resource ARNs.
	Region    string
	AccountID string
	// Now overrides the clock (tests).
	Now func() time.Time
}

// Engine implements the OpenCodeDeploy domain operations. It is safe for
// concurrent use.
type Engine struct {
	store kv.Store
	opts  Options
	// deployMu serialises deployment state transitions (CreateDeployment,
	// StopDeployment, batch operations and the progress ticker).
	deployMu sync.Mutex
}

// New creates an Engine on store and installs the predefined deployment
// configurations.
func New(store kv.Store, opts Options) (*Engine, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	e := &Engine{store: store, opts: opts}
	if err := e.installPredefinedConfigs(); err != nil {
		return nil, err
	}
	if err := e.indexActiveDeployments(); err != nil {
		return nil, err
	}
	return e, nil
}

// indexActiveDeployments (re)builds the active deployment index at startup,
// which also indexes deployments stored before the index existed.
func (e *Engine) indexActiveDeployments() error {
	return e.store.Update(func(tx kv.Tx) error {
		records, err := kv.ListJSON[deploymentRecord](tx, bucketDeployments, "")
		if err != nil {
			return err
		}
		for _, rec := range records {
			if rec.Status == DeploymentReady || rec.Status == DeploymentInProgress {
				if err := tx.Put(bucketActive, rec.DeploymentId, []byte{1}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Store returns the underlying kv store.
func (e *Engine) Store() kv.Store { return e.store }

// Region returns the configured region.
func (e *Engine) Region() string { return e.opts.Region }

func (e *Engine) now() time.Time { return e.opts.Now().UTC() }

// newID returns a prefixed 32-character hex ID, the CodeDeploy ID format.
func newID(prefix string) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%s%d", prefix, time.Now().UnixNano())
	}
	return prefix + hex.EncodeToString(b)
}

// predefinedConfigs are the CodeDeploy built-in deployment configurations.
var predefinedConfigs = []DeploymentConfig{
	{DeploymentConfigName: ConfigAllAtOnce, Description: "The default configuration that deploys an application revision to all instances at once",
		MinimumHealthyHosts: &MinimumHealthyHosts{Type: "HOST_COUNT", Value: 0}, IsDefault: true},
	{DeploymentConfigName: ConfigHalfAtATime, Description: "Deploys to half of the instances at a time, keeping the rest healthy",
		MinimumHealthyHosts: &MinimumHealthyHosts{Type: "FLEET_PERCENT", Value: 50}},
	{DeploymentConfigName: ConfigOneAtATime, Description: "Deploys to one instance at a time",
		MinimumHealthyHosts: &MinimumHealthyHosts{Type: "HOST_COUNT", Value: 1}},
	{DeploymentConfigName: ConfigAllAtOnceTraffic, Description: "Shifts all traffic to replacement instances at once",
		MinimumHealthyHosts: &MinimumHealthyHosts{Type: "HOST_COUNT", Value: 0}, ComputePlatform: "Server"},
	{DeploymentConfigName: ConfigHalfAtATimeTraffic, Description: "Shifts traffic to half of the replacement instances at a time",
		MinimumHealthyHosts: &MinimumHealthyHosts{Type: "FLEET_PERCENT", Value: 50}, ComputePlatform: "Server"},
	{DeploymentConfigName: ConfigOneAtATimeTraffic, Description: "Shifts traffic to one replacement instance at a time",
		MinimumHealthyHosts: &MinimumHealthyHosts{Type: "HOST_COUNT", Value: 1}, ComputePlatform: "Server"},
}

func (e *Engine) installPredefinedConfigs() error {
	return e.store.Update(func(tx kv.Tx) error {
		for _, c := range predefinedConfigs {
			if err := kv.PutJSON(tx, bucketConfigs, c.DeploymentConfigName, c); err != nil {
				return err
			}
		}
		return nil
	})
}

// IsPredefinedConfig reports whether name is a CodeDeploy built-in
// configuration.
func IsPredefinedConfig(name string) bool {
	return strings.HasPrefix(name, "CodeDeployDefault.")
}

// ---------------------------------------------------------------------------
// Applications
// ---------------------------------------------------------------------------

// ApplicationInput are the parameters of CreateApplication.
type ApplicationInput struct {
	ApplicationName string
	Description     *string
	Tags            Tags
}

// CreateApplication creates an application.
func (e *Engine) CreateApplication(in ApplicationInput) (*Application, error) {
	if err := validateName(in.ApplicationName, "application"); err != nil {
		return nil, err
	}
	now := NewTime(e.now())
	app := &Application{
		ApplicationId:   newID("app-"),
		ApplicationName: in.ApplicationName,
		Description:     deref(in.Description),
		CreatedAt:       now,
		Tags:            in.Tags,
	}
	err := e.store.Update(func(tx kv.Tx) error {
		if err := e.appNameTaken(tx, in.ApplicationName); err != nil {
			return err
		}
		if err := kv.PutJSON(tx, bucketApps, app.ApplicationId, app); err != nil {
			return err
		}
		return e.putTags(tx, e.ApplicationArn(app.ApplicationName), in.Tags)
	})
	if err != nil {
		return nil, err
	}
	return app, nil
}

// GetApplication returns an application by name.
func (e *Engine) GetApplication(name string) (*Application, error) {
	var app *Application
	err := e.store.View(func(r kv.Reader) error {
		a, err := e.resolveApplication(r, name)
		app = a
		return err
	})
	return app, err
}

// UpdateApplication updates an application's description.
func (e *Engine) UpdateApplication(name string, newDescription *string) (*Application, error) {
	var app *Application
	err := e.store.Update(func(tx kv.Tx) error {
		a, err := e.resolveApplication(tx, name)
		if err != nil {
			return err
		}
		if newDescription != nil {
			a.Description = *newDescription
		}
		app = a
		return kv.PutJSON(tx, bucketApps, a.ApplicationId, a)
	})
	return app, err
}

// DeleteApplication deletes an application and its deployment groups and
// deployments.
func (e *Engine) DeleteApplication(name string) error {
	return e.store.Update(func(tx kv.Tx) error {
		a, err := e.resolveApplication(tx, name)
		if err != nil {
			return err
		}
		if err := tx.Delete(bucketApps, a.ApplicationId); err != nil {
			return err
		}
		if err := tx.Delete(bucketTags, e.ApplicationArn(a.ApplicationName)); err != nil {
			return err
		}
		groups, err := kv.ListJSON[DeploymentGroup](tx, bucketGroups, "")
		if err != nil {
			return err
		}
		for _, g := range groups {
			if g.ApplicationName == a.ApplicationName {
				if err := tx.Delete(bucketGroups, g.DeploymentGroupId); err != nil {
					return err
				}
				if err := tx.Delete(bucketTags, e.GroupArn(a.ApplicationName, g.DeploymentGroupName)); err != nil {
					return err
				}
			}
		}
		deployments, err := kv.ListJSON[Deployment](tx, bucketDeployments, "")
		if err != nil {
			return err
		}
		for _, d := range deployments {
			if d.ApplicationName == a.ApplicationName {
				if err := tx.Delete(bucketDeployments, d.DeploymentId); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// ListApplications lists applications sorted by name.
func (e *Engine) ListApplications() ([]Application, error) {
	var apps []Application
	err := e.store.View(func(r kv.Reader) error {
		var err error
		apps, err = kv.ListJSON[Application](r, bucketApps, "")
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(apps, func(i, j int) bool {
		return strings.ToLower(apps[i].ApplicationName) < strings.ToLower(apps[j].ApplicationName)
	})
	return apps, nil
}

// resolveApplication finds an application by name.
func (e *Engine) resolveApplication(r kv.Reader, name string) (*Application, error) {
	apps, err := kv.ListJSON[Application](r, bucketApps, "")
	if err != nil {
		return nil, err
	}
	for i := range apps {
		if apps[i].ApplicationName == name {
			return &apps[i], nil
		}
	}
	return nil, notFound(CodeNotFound, "Application not found: %s", name)
}

// appNameTaken reports a NameConflictException when an application with the
// name already exists.
func (e *Engine) appNameTaken(r kv.Reader, name string) error {
	apps, err := kv.ListJSON[Application](r, bucketApps, "")
	if err != nil {
		return err
	}
	for i := range apps {
		if apps[i].ApplicationName == name {
			return nameTaken("An application with the name %s already exists", name)
		}
	}
	return nil
}

// validateName checks a resource name: 1-100 characters, letters, digits,
// hyphens, underscores, periods and spaces.
func validateName(name, what string) error {
	if name == "" {
		return badRequest("The %s name is required", what)
	}
	if len(name) > 100 {
		return invalidName("The %s name must be at most 100 characters", what)
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '-' || c == '_' || c == '.' || c == ' ') {
			return invalidName("The %s name contains an invalid character %q", what, c)
		}
	}
	return nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ARN helpers.

// ApplicationArn returns the ARN of an application.
func (e *Engine) ApplicationArn(name string) string {
	return fmt.Sprintf("arn:aws:codedeploy:%s:%s:application:%s", e.opts.Region, e.opts.AccountID, name)
}

// GroupArn returns the ARN of a deployment group
// (application:<app>:deploymentgroup:<group>).
func (e *Engine) GroupArn(appName, groupName string) string {
	return fmt.Sprintf("arn:aws:codedeploy:%s:%s:application:%s:deploymentgroup:%s",
		e.opts.Region, e.opts.AccountID, appName, groupName)
}

// ConfigArn returns the ARN of a deployment configuration.
func (e *Engine) ConfigArn(name string) string {
	return fmt.Sprintf("arn:aws:codedeploy:%s:%s:deploymentconfig:%s", e.opts.Region, e.opts.AccountID, name)
}

// DeploymentArn returns the ARN of a deployment.
func (e *Engine) DeploymentArn(deploymentID string) string {
	return fmt.Sprintf("arn:aws:codedeploy:%s:%s:deployment:%s", e.opts.Region, e.opts.AccountID, deploymentID)
}
