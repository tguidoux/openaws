package flags

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// Predefined deployment strategies (IDs are the AppConfig ones, plus
// OpenFlags.Instant which completes immediately: used by one-click toggles).
const (
	StrategyAllAtOnce = "AppConfig.AllAtOnce"
	StrategyInstant   = "OpenFlags.Instant"
)

var predefinedStrategies = []DeploymentStrategy{
	{Id: "AppConfig.AllAtOnce", Name: "AppConfig.AllAtOnce", Description: "Quick: all clients at once, then a 10 minute bake",
		GrowthType: GrowthLinear, GrowthFactor: 100, FinalBakeTimeInMinutes: 10},
	{Id: "AppConfig.Linear50PercentEvery30Seconds", Name: "AppConfig.Linear50PercentEvery30Seconds", Description: "Testing/demo: 50% every 30 seconds",
		GrowthType: GrowthLinear, GrowthFactor: 50, DeploymentDurationInMinutes: 1, FinalBakeTimeInMinutes: 1},
	{Id: "AppConfig.Linear20PercentEvery6Minutes", Name: "AppConfig.Linear20PercentEvery6Minutes", Description: "AWS recommended: 20% every 6 minutes",
		GrowthType: GrowthLinear, GrowthFactor: 20, DeploymentDurationInMinutes: 30, FinalBakeTimeInMinutes: 30},
	{Id: "AppConfig.Canary10Percent20Minutes", Name: "AppConfig.Canary10Percent20Minutes", Description: "AWS recommended: exponential from 10% over 20 minutes",
		GrowthType: GrowthExponential, GrowthFactor: 10, DeploymentDurationInMinutes: 20, FinalBakeTimeInMinutes: 10},
	{Id: StrategyInstant, Name: StrategyInstant, Description: "OpenFlags: all clients at once, no bake time",
		GrowthType: GrowthLinear, GrowthFactor: 100},
}

func (e *Engine) installPredefinedStrategies() error {
	return e.store.Update(func(tx kv.Tx) error {
		for _, s := range predefinedStrategies {
			s.ReplicateTo = "NONE"
			if err := kv.PutJSON(tx, bucketStrategies, s.Id, s); err != nil {
				return err
			}
		}
		return nil
	})
}

func isPredefinedStrategy(id string) bool {
	return strings.HasPrefix(id, "AppConfig.") || strings.HasPrefix(id, "OpenFlags.")
}

// StrategyInput are the parameters of Create/UpdateDeploymentStrategy.
type StrategyInput struct {
	Name                        string
	Description                 *string
	DeploymentDurationInMinutes *int
	FinalBakeTimeInMinutes      *int
	GrowthFactor                *float64
	GrowthType                  *string
	ReplicateTo                 string
	Tags                        map[string]string
}

func validateStrategy(s *DeploymentStrategy) error {
	if s.DeploymentDurationInMinutes < 0 || s.DeploymentDurationInMinutes > 1440 {
		return badRequest("DeploymentDurationInMinutes must be between 0 and 1440")
	}
	if s.FinalBakeTimeInMinutes < 0 || s.FinalBakeTimeInMinutes > 1440 {
		return badRequest("FinalBakeTimeInMinutes must be between 0 and 1440")
	}
	if s.GrowthFactor < 1 || s.GrowthFactor > 100 {
		return badRequest("GrowthFactor must be between 1 and 100")
	}
	if s.GrowthType != GrowthLinear && s.GrowthType != GrowthExponential {
		return badRequest("GrowthType must be LINEAR or EXPONENTIAL")
	}
	return nil
}

// CreateDeploymentStrategy creates a custom deployment strategy.
func (e *Engine) CreateDeploymentStrategy(ctx context.Context, in StrategyInput) (*DeploymentStrategy, error) {
	if err := validateName(in.Name); err != nil {
		return nil, err
	}
	if in.DeploymentDurationInMinutes == nil || in.GrowthFactor == nil {
		return nil, badRequest("DeploymentDurationInMinutes and GrowthFactor are required")
	}
	s := &DeploymentStrategy{Id: newID(), Name: in.Name, DeploymentDurationInMinutes: *in.DeploymentDurationInMinutes,
		GrowthFactor: *in.GrowthFactor, GrowthType: GrowthLinear, ReplicateTo: "NONE"}
	if in.Description != nil {
		s.Description = *in.Description
	}
	if in.FinalBakeTimeInMinutes != nil {
		s.FinalBakeTimeInMinutes = *in.FinalBakeTimeInMinutes
	}
	if in.GrowthType != nil {
		s.GrowthType = *in.GrowthType
	}
	if in.ReplicateTo != "" {
		s.ReplicateTo = in.ReplicateTo
	}
	if err := validateStrategy(s); err != nil {
		return nil, err
	}
	err := e.store.Update(func(tx kv.Tx) error {
		if err := kv.PutJSON(tx, bucketStrategies, s.Id, s); err != nil {
			return err
		}
		if err := e.putTags(tx, e.StrategyArn(s.Id), in.Tags); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "CreateDeploymentStrategy", ResourceType: "DeploymentStrategy",
			ResourceID: s.Id, Summary: auditf("created deployment strategy %q", s.Name)})
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func getStrategy(r kv.Reader, id string, out *DeploymentStrategy) error {
	if err := kv.GetJSON(r, bucketStrategies, id, out); err != nil {
		if err == kv.ErrNotFound {
			return notFound("DeploymentStrategy", "Deployment strategy %s not found", id)
		}
		return err
	}
	return nil
}

// GetDeploymentStrategy returns a strategy by ID (or name).
func (e *Engine) GetDeploymentStrategy(id string) (*DeploymentStrategy, error) {
	var s DeploymentStrategy
	err := e.store.View(func(r kv.Reader) error { return resolveStrategy(r, id, &s) })
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func resolveStrategy(r kv.Reader, idOrName string, out *DeploymentStrategy) error {
	err := getStrategy(r, idOrName, out)
	if !IsNotFound(err) {
		return err
	}
	all, lerr := kv.ListJSON[DeploymentStrategy](r, bucketStrategies, "")
	if lerr != nil {
		return lerr
	}
	for _, s := range all {
		if s.Name == idOrName {
			*out = s
			return nil
		}
	}
	return err
}

// ListDeploymentStrategies lists predefined strategies first, then custom
// ones by name.
func (e *Engine) ListDeploymentStrategies(maxResults int, nextToken string) (Page[DeploymentStrategy], error) {
	var all []DeploymentStrategy
	err := e.store.View(func(r kv.Reader) error {
		var err error
		all, err = kv.ListJSON[DeploymentStrategy](r, bucketStrategies, "")
		return err
	})
	if err != nil {
		return Page[DeploymentStrategy]{}, err
	}
	sort.SliceStable(all, func(i, j int) bool {
		pi, pj := isPredefinedStrategy(all[i].Id), isPredefinedStrategy(all[j].Id)
		if pi != pj {
			return pi
		}
		return lessByName(all[i].Name, all[j].Name, all[i].Id, all[j].Id)
	})
	return paginate(all, maxResults, nextToken)
}

// UpdateDeploymentStrategy updates a custom strategy.
func (e *Engine) UpdateDeploymentStrategy(ctx context.Context, id string, in StrategyInput) (*DeploymentStrategy, error) {
	if isPredefinedStrategy(id) {
		return nil, badRequest("Predefined deployment strategies cannot be modified")
	}
	var s DeploymentStrategy
	err := e.store.Update(func(tx kv.Tx) error {
		if err := getStrategy(tx, id, &s); err != nil {
			return err
		}
		if in.Description != nil {
			s.Description = *in.Description
		}
		if in.DeploymentDurationInMinutes != nil {
			s.DeploymentDurationInMinutes = *in.DeploymentDurationInMinutes
		}
		if in.FinalBakeTimeInMinutes != nil {
			s.FinalBakeTimeInMinutes = *in.FinalBakeTimeInMinutes
		}
		if in.GrowthFactor != nil {
			s.GrowthFactor = *in.GrowthFactor
		}
		if in.GrowthType != nil {
			s.GrowthType = *in.GrowthType
		}
		if err := validateStrategy(&s); err != nil {
			return err
		}
		if err := kv.PutJSON(tx, bucketStrategies, id, s); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "UpdateDeploymentStrategy", ResourceType: "DeploymentStrategy",
			ResourceID: id, Summary: auditf("updated deployment strategy %q", s.Name)})
	})
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// DeleteDeploymentStrategy deletes a custom strategy.
func (e *Engine) DeleteDeploymentStrategy(ctx context.Context, id string) error {
	if isPredefinedStrategy(id) {
		return badRequest("Predefined deployment strategies cannot be deleted")
	}
	return e.store.Update(func(tx kv.Tx) error {
		var s DeploymentStrategy
		if err := getStrategy(tx, id, &s); err != nil {
			return err
		}
		if err := tx.Delete(bucketStrategies, id); err != nil {
			return err
		}
		if err := tx.Delete(bucketTags, e.StrategyArn(id)); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "DeleteDeploymentStrategy", ResourceType: "DeploymentStrategy",
			ResourceID: id, Summary: auditf("deleted deployment strategy %q", s.Name)})
	})
}

// ---------------------------------------------------------------------------
// Deployments
// ---------------------------------------------------------------------------

// deploymentRecord is the stored deployment: the AppConfig shape plus the
// internal bookkeeping needed for rollbacks.
type deploymentRecord struct {
	Deployment
	VersionNumber   int `json:"_versionNumber"`
	PreviousVersion int `json:"_previousVersion"`
}

func activeKey(appID, envID, profileID string) string { return key(appID, envID, profileID) }

func deploymentKey(appID, envID string, n int) string { return key(appID, envID, numKey(n)) }

func (e *Engine) getDeployment(r kv.Reader, appID, envID, number string, out *Deployment) error {
	n, err := strconv.Atoi(number)
	if err != nil {
		return badRequest("Invalid DeploymentNumber %q", number)
	}
	var rec deploymentRecord
	if err := getDeploymentRecord(r, appID, envID, n, &rec); err != nil {
		return err
	}
	*out = rec.Deployment
	return nil
}

func getDeploymentRecord(r kv.Reader, appID, envID string, n int, out *deploymentRecord) error {
	if err := kv.GetJSON(r, bucketDeployments, deploymentKey(appID, envID, n), out); err != nil {
		if err == kv.ErrNotFound {
			var env Environment
			if err := getEnv(r, appID, envID, &env); err != nil {
				return err
			}
			return notFound("Deployment", "Deployment %d not found", n)
		}
		return err
	}
	return nil
}

// StartDeploymentInput are the parameters of StartDeployment.
type StartDeploymentInput struct {
	DeploymentStrategyId   string
	ConfigurationProfileId string
	ConfigurationVersion   string
	Description            string
	Tags                   map[string]string
}

// StartDeployment starts rolling a configuration version out to an
// environment. Only one deployment can be in progress per environment.
func (e *Engine) StartDeployment(ctx context.Context, appID, envID string, in StartDeploymentInput) (*Deployment, error) {
	e.deployMu.Lock()
	defer e.deployMu.Unlock()
	var rec deploymentRecord
	err := e.store.Update(func(tx kv.Tx) error {
		var env Environment
		if err := getEnv(tx, appID, envID, &env); err != nil {
			return err
		}
		if env.State == EnvDeploying {
			return conflict("Environment %s already has a deployment in progress", env.Name)
		}
		var profile ConfigurationProfile
		if err := getProfile(tx, appID, in.ConfigurationProfileId, &profile); err != nil {
			return err
		}
		var strategy DeploymentStrategy
		if err := resolveStrategy(tx, in.DeploymentStrategyId, &strategy); err != nil {
			return err
		}
		version, err := resolveVersion(tx, appID, profile.Id, in.ConfigurationVersion)
		if err != nil {
			return err
		}
		if err := validateContent(&profile, version.Content, version.ContentType); err != nil {
			return err
		}
		var active activeConfig
		if err := kv.GetJSON(tx, bucketActive, activeKey(appID, envID, profile.Id), &active); err != nil && err != kv.ErrNotFound {
			return err
		}
		n, err := nextCounter(tx, key("deployment", appID, envID))
		if err != nil {
			return err
		}
		now := e.now()
		rec = deploymentRecord{
			Deployment: Deployment{
				ApplicationId: appID, EnvironmentId: envID, DeploymentStrategyId: strategy.Id,
				ConfigurationProfileId: profile.Id, DeploymentNumber: n, ConfigurationName: profile.Name,
				ConfigurationLocationUri: profile.LocationUri, ConfigurationVersion: strconv.Itoa(version.VersionNumber),
				Description: in.Description, DeploymentDurationInMinutes: strategy.DeploymentDurationInMinutes,
				GrowthType: strategy.GrowthType, GrowthFactor: strategy.GrowthFactor,
				FinalBakeTimeInMinutes: strategy.FinalBakeTimeInMinutes, State: DeploymentDeploying,
				StartedAt: NewTime(now), VersionLabel: version.VersionLabel,
				EventLog: []DeploymentEvent{{EventType: EventDeploymentStarted, TriggeredBy: "USER",
					Description: "Deployment started", OccurredAt: NewTime(now)}},
			},
			VersionNumber:   version.VersionNumber,
			PreviousVersion: active.StableVersion,
		}
		active.TargetVersion = version.VersionNumber
		active.DeploymentNumber = n
		e.advance(&rec, &active, now)
		if err := kv.PutJSON(tx, bucketActive, activeKey(appID, envID, profile.Id), active); err != nil {
			return err
		}
		if err := kv.PutJSON(tx, bucketDeployments, deploymentKey(appID, envID, n), rec); err != nil {
			return err
		}
		if rec.State == DeploymentComplete {
			env.State = EnvReadyForDeployment
		} else {
			env.State = EnvDeploying
			if err := tx.Put(bucketInProgress, key(appID, envID), []byte(strconv.Itoa(n))); err != nil {
				return err
			}
		}
		if err := kv.PutJSON(tx, bucketEnvs, key(appID, envID), env); err != nil {
			return err
		}
		if err := e.putTags(tx, e.DeploymentArn(appID, envID, n), in.Tags); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "StartDeployment", ResourceType: "Deployment",
			ResourceID: key(envID, strconv.Itoa(n)), ApplicationId: appID,
			Summary: auditf("deploying %q version %d to %q with %s", profile.Name, version.VersionNumber, env.Name, strategy.Name)})
	})
	if err != nil {
		return nil, err
	}
	return &rec.Deployment, nil
}

// percentageAt returns the rollout percentage after elapsed time, following
// the strategy's growth type: LINEAR adds GrowthFactor% every step,
// EXPONENTIAL starts at GrowthFactor% and doubles; steps are spread evenly
// over the deployment duration and the first step happens immediately.
func percentageAt(d *Deployment, elapsed time.Duration) float64 {
	duration := time.Duration(d.DeploymentDurationInMinutes) * time.Minute
	if duration <= 0 || elapsed >= duration || d.GrowthFactor >= 100 {
		return 100
	}
	g := d.GrowthFactor
	var steps int
	if d.GrowthType == GrowthExponential {
		steps = 1
		for p := g; p < 100; p *= 2 {
			steps++
		}
	} else {
		steps = int(math.Ceil(100 / g))
	}
	interval := duration / time.Duration(steps)
	k := int(elapsed/interval) + 1
	var pct float64
	if d.GrowthType == GrowthExponential {
		pct = g * math.Pow(2, float64(k-1))
	} else {
		pct = g * float64(k)
	}
	return math.Min(100, math.Round(pct*100)/100)
}

// advance moves a deployment forward to now: updates the percentage, starts
// the bake time and completes it. It returns true when anything changed.
func (e *Engine) advance(rec *deploymentRecord, active *activeConfig, now time.Time) bool {
	d := &rec.Deployment
	if d.State != DeploymentDeploying && d.State != DeploymentBaking {
		return false
	}
	changed := false
	elapsed := now.Sub(d.StartedAt.Time)
	pct := percentageAt(d, elapsed)
	if pct != d.PercentageComplete {
		d.PercentageComplete = pct
		d.EventLog = append(d.EventLog, DeploymentEvent{EventType: EventPercentageUpdated, TriggeredBy: "APPCONFIG",
			Description: fmt.Sprintf("Configuration available to %g%% of clients", pct), OccurredAt: NewTime(now)})
		changed = true
	}
	if pct < 100 {
		return changed
	}
	duration := time.Duration(d.DeploymentDurationInMinutes) * time.Minute
	bake := time.Duration(d.FinalBakeTimeInMinutes) * time.Minute
	if d.State == DeploymentDeploying && bake > 0 {
		d.State = DeploymentBaking
		d.EventLog = append(d.EventLog, DeploymentEvent{EventType: EventBakeTimeStarted, TriggeredBy: "APPCONFIG",
			Description: fmt.Sprintf("Deployment bake time started (%d minutes)", d.FinalBakeTimeInMinutes), OccurredAt: NewTime(now)})
		changed = true
	}
	if elapsed >= duration+bake {
		d.State = DeploymentComplete
		d.CompletedAt = NewTime(now)
		d.EventLog = append(d.EventLog, DeploymentEvent{EventType: EventDeploymentCompleted, TriggeredBy: "APPCONFIG",
			Description: "Deployment completed", OccurredAt: NewTime(now)})
		if active.DeploymentNumber == d.DeploymentNumber {
			active.StableVersion = rec.VersionNumber
			active.TargetVersion = 0
		}
		changed = true
	}
	return changed
}

// Tick advances every in-progress deployment to the current time. The
// server calls it periodically.
func (e *Engine) Tick() error {
	e.deployMu.Lock()
	defer e.deployMu.Unlock()
	return e.store.Update(func(tx kv.Tx) error {
		entries, err := tx.List(bucketInProgress, "")
		if err != nil {
			return err
		}
		now := e.now()
		for _, en := range entries {
			parts := strings.SplitN(en.Key, "/", 2)
			if len(parts) != 2 {
				continue
			}
			appID, envID := parts[0], parts[1]
			n, _ := strconv.Atoi(string(en.Value))
			var rec deploymentRecord
			if err := kv.GetJSON(tx, bucketDeployments, deploymentKey(appID, envID, n), &rec); err != nil {
				if err == kv.ErrNotFound {
					if err := tx.Delete(bucketInProgress, en.Key); err != nil {
						return err
					}
					continue
				}
				return err
			}
			aKey := activeKey(appID, envID, rec.ConfigurationProfileId)
			var active activeConfig
			if err := kv.GetJSON(tx, bucketActive, aKey, &active); err != nil && err != kv.ErrNotFound {
				return err
			}
			if !e.advance(&rec, &active, now) {
				continue
			}
			if err := kv.PutJSON(tx, bucketDeployments, deploymentKey(appID, envID, n), rec); err != nil {
				return err
			}
			if err := kv.PutJSON(tx, bucketActive, aKey, active); err != nil {
				return err
			}
			if rec.State == DeploymentComplete {
				if err := e.setEnvState(tx, appID, envID, EnvReadyForDeployment); err != nil {
					return err
				}
				if err := tx.Delete(bucketInProgress, en.Key); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (e *Engine) setEnvState(tx kv.Tx, appID, envID, state string) error {
	var env Environment
	if err := kv.GetJSON(tx, bucketEnvs, key(appID, envID), &env); err != nil {
		if err == kv.ErrNotFound {
			return nil
		}
		return err
	}
	env.State = state
	return kv.PutJSON(tx, bucketEnvs, key(appID, envID), env)
}

// GetDeployment returns a deployment.
func (e *Engine) GetDeployment(appID, envID string, n int) (*Deployment, error) {
	var rec deploymentRecord
	if err := e.store.View(func(r kv.Reader) error { return getDeploymentRecord(r, appID, envID, n, &rec) }); err != nil {
		return nil, err
	}
	return &rec.Deployment, nil
}

// ListDeployments lists an environment's deployments, newest first.
func (e *Engine) ListDeployments(appID, envID string, maxResults int, nextToken string) (Page[Deployment], error) {
	var out Page[Deployment]
	err := e.store.View(func(r kv.Reader) error {
		var env Environment
		if err := getEnv(r, appID, envID, &env); err != nil {
			return err
		}
		// Deployments are numbered in creation order and listed newest first.
		page, err := pageNewestFirst[deploymentRecord](r, bucketDeployments, key(appID, envID)+"/", nextToken, maxResults, nil)
		if err != nil {
			return err
		}
		out.Items = make([]Deployment, len(page.Items))
		for i := range page.Items {
			out.Items[i] = page.Items[i].Deployment
		}
		out.NextToken = page.NextToken
		return nil
	})
	return out, err
}

// StopDeployment stops an in-progress deployment (rolling back to the
// previous version), or, with allowRevert, reverts a completed deployment
// to the version it replaced.
func (e *Engine) StopDeployment(ctx context.Context, appID, envID string, n int, allowRevert bool) (*Deployment, error) {
	e.deployMu.Lock()
	defer e.deployMu.Unlock()
	var rec deploymentRecord
	err := e.store.Update(func(tx kv.Tx) error {
		if err := getDeploymentRecord(tx, appID, envID, n, &rec); err != nil {
			return err
		}
		aKey := activeKey(appID, envID, rec.ConfigurationProfileId)
		var active activeConfig
		if err := kv.GetJSON(tx, bucketActive, aKey, &active); err != nil && err != kv.ErrNotFound {
			return err
		}
		now := e.now()
		switch rec.State {
		case DeploymentDeploying, DeploymentBaking:
			rec.State = DeploymentRolledBack
			rec.EventLog = append(rec.EventLog,
				DeploymentEvent{EventType: EventRollbackStarted, TriggeredBy: "USER", Description: "Rollback initiated by user", OccurredAt: NewTime(now)},
				DeploymentEvent{EventType: EventRollbackCompleted, TriggeredBy: "APPCONFIG", Description: "Rollback completed", OccurredAt: NewTime(now)})
			if active.DeploymentNumber == n {
				active.TargetVersion = 0
			}
			if err := e.setEnvState(tx, appID, envID, EnvRolledBack); err != nil {
				return err
			}
			if err := tx.Delete(bucketInProgress, key(appID, envID)); err != nil {
				return err
			}
		case DeploymentComplete:
			if !allowRevert {
				return badRequest("Deployment %d is already complete; set AllowRevert to revert it", n)
			}
			if active.StableVersion != rec.VersionNumber || active.DeploymentNumber != n {
				return conflict("Deployment %d is no longer the latest deployment of this configuration", n)
			}
			rec.State = DeploymentReverted
			rec.EventLog = append(rec.EventLog, DeploymentEvent{EventType: EventRevertCompleted, TriggeredBy: "USER",
				Description: fmt.Sprintf("Reverted to version %d", rec.PreviousVersion), OccurredAt: NewTime(now)})
			active.StableVersion = rec.PreviousVersion
			active.TargetVersion = 0
			if err := e.setEnvState(tx, appID, envID, EnvReverted); err != nil {
				return err
			}
		default:
			return badRequest("Deployment %d is %s and cannot be stopped", n, rec.State)
		}
		if err := kv.PutJSON(tx, bucketActive, aKey, active); err != nil {
			return err
		}
		if err := kv.PutJSON(tx, bucketDeployments, deploymentKey(appID, envID, n), rec); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "StopDeployment", ResourceType: "Deployment",
			ResourceID: key(envID, strconv.Itoa(n)), ApplicationId: appID,
			Summary: auditf("deployment %d %s", n, strings.ToLower(strings.ReplaceAll(rec.State, "_", " ")))})
	})
	if err != nil {
		return nil, err
	}
	return &rec.Deployment, nil
}

// DeployedState describes what an environment serves for a profile.
type DeployedState struct {
	// StableVersion is served to every client (0 = nothing deployed).
	StableVersion int
	// TargetVersion is being rolled out to PercentageComplete% of clients.
	TargetVersion      int
	PercentageComplete float64
	// Deployment is the latest deployment of the profile (nil if none).
	Deployment *Deployment
}

// GetDeployedState returns the deployed versions of a profile in an
// environment.
func (e *Engine) GetDeployedState(appID, envID, profileID string) (*DeployedState, error) {
	var st DeployedState
	err := e.store.View(func(r kv.Reader) error { return e.deployedState(r, appID, envID, profileID, &st) })
	if err != nil {
		return nil, err
	}
	return &st, nil
}

func (e *Engine) deployedState(r kv.Reader, appID, envID, profileID string, st *DeployedState) error {
	var active activeConfig
	if err := kv.GetJSON(r, bucketActive, activeKey(appID, envID, profileID), &active); err != nil {
		if err == kv.ErrNotFound {
			return nil
		}
		return err
	}
	st.StableVersion = active.StableVersion
	st.TargetVersion = active.TargetVersion
	if active.DeploymentNumber > 0 {
		var rec deploymentRecord
		if err := kv.GetJSON(r, bucketDeployments, deploymentKey(appID, envID, active.DeploymentNumber), &rec); err == nil {
			st.Deployment = &rec.Deployment
			if active.TargetVersion != 0 {
				st.PercentageComplete = rec.PercentageComplete
			}
		}
	}
	return nil
}

// versionForClient picks the version a client receives: during a gradual
// deployment, clients are hashed into the rollout by clientID so each
// client consistently sees the same version.
func versionForClient(st *DeployedState, clientID string) int {
	if st.TargetVersion == 0 {
		return st.StableVersion
	}
	if st.StableVersion == 0 || st.PercentageComplete >= 100 {
		return st.TargetVersion
	}
	seed := "deployment-" + strconv.Itoa(st.Deployment.DeploymentNumber)
	if rolloutBucket(seed, clientID) < st.PercentageComplete/100 {
		return st.TargetVersion
	}
	return st.StableVersion
}
