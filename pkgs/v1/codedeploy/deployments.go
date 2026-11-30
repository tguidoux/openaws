package codedeploy

import (
	"fmt"
	"sort"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// deploymentRecord is the stored deployment plus its per-instance state.
type deploymentRecord struct {
	Deployment
	// Instances is the per-instance lifecycle state of the deployment.
	Instances []InstanceSummary `json:"instances"`
}

// DeploymentInput are the parameters of CreateDeployment.
type DeploymentInput struct {
	ApplicationName               string
	DeploymentGroupName           string
	Revision                      *Revision
	Description                   *string
	DeploymentConfigName          string
	IgnoreApplicationStopFailures bool
	FileExistsBehavior            string
	AutoRollbackConfiguration     *AutoRollbackConfiguration
	UpdateOutdatedInstancesOnly   bool
	TargetInstances               *TargetInstances
}

// lifecycleEvents is the ordered list of lifecycle events of an in-place
// deployment.
var lifecycleEvents = []string{
	EventApplicationStop, EventDownloadBundle, EventBeforeInstall, EventInstall,
	EventAfterInstall, EventApplicationStart, EventValidateService,
}

// CreateDeployment deploys a revision to a deployment group. The deployment
// starts immediately: each selected instance gets the full lifecycle event
// list, and the deployment progresses with the deployment configuration's
// minimum healthy hosts (the ticker advances it).
func (e *Engine) CreateDeployment(in DeploymentInput) (*Deployment, error) {
	e.deployMu.Lock()
	defer e.deployMu.Unlock()
	if in.Revision == nil {
		return nil, badRequest("revision is required")
	}
	now := e.now()
	var out *Deployment
	err := e.store.Update(func(tx kv.Tx) error {
		group, err := e.resolveGroup(tx, in.ApplicationName, in.DeploymentGroupName)
		if err != nil {
			return err
		}
		configName := in.DeploymentConfigName
		if configName == "" {
			configName = group.DeploymentConfigName
		}
		if configName == "" {
			configName = ConfigAllAtOnce
		}
		cfg, err := e.resolveConfig(tx, configName)
		if err != nil {
			return err
		}
		instances := e.groupInstances(tx, group)
		rec := deploymentRecord{Instances: []InstanceSummary{}}
		d := &rec.Deployment
		d.DeploymentId = newID("d-")
		d.ApplicationName = in.ApplicationName
		d.DeploymentGroupName = in.DeploymentGroupName
		d.DeploymentConfigName = configName
		d.DeploymentCreator = "User"
		d.DeploymentType = "IN_PLACE"
		d.Revision = in.Revision
		d.Status = DeploymentInProgress
		d.CreateTime = NewTime(now)
		d.StartTime = NewTime(now)
		d.Description = deref(in.Description)
		d.IgnoreApplicationStopFailures = in.IgnoreApplicationStopFailures
		d.FileExistsBehavior = in.FileExistsBehavior
		d.AutoRollbackConfiguration = in.AutoRollbackConfiguration
		d.UpdateOutdatedInstancesOnly = in.UpdateOutdatedInstancesOnly
		d.TargetInstances = in.TargetInstances
		d.DeploymentStyle = &DeploymentStyle{DeploymentType: "IN_PLACE", DeploymentOption: "WITHOUT_TRAFFIC_CONTROL"}
		for _, inst := range instances {
			rec.Instances = append(rec.Instances, InstanceSummary{
				DeploymentId:    d.DeploymentId,
				InstanceId:      inst.InstanceId,
				Status:          InstancePending,
				LastUpdatedAt:   NewTime(now),
				LifecycleEvents: pendingEvents(now),
			})
		}
		// Seed the deployment with the configuration's batch size.
		e.startBatches(tx, &rec, cfg, now)
		out = &rec.Deployment
		return kv.PutJSON(tx, bucketDeployments, d.DeploymentId, rec)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// pendingEvents builds the full lifecycle event list in Pending state.
func pendingEvents(now time.Time) []LifecycleEvent {
	events := make([]LifecycleEvent, 0, len(lifecycleEvents))
	for _, name := range lifecycleEvents {
		events = append(events, LifecycleEvent{LifecycleEventName: name, Status: EventPending})
	}
	return events
}

// batchSize returns how many instances deploy at once for a configuration.
func batchSize(cfg *DeploymentConfig, total int) int {
	if cfg == nil || cfg.MinimumHealthyHosts == nil || total <= 0 {
		return total
	}
	mhh := cfg.MinimumHealthyHosts
	switch mhh.Type {
	case "HOST_COUNT":
		return total - mhh.Value
	case "FLEET_PERCENT":
		return total - total*mhh.Value/100
	default:
		return total
	}
}

// startBatches moves the first batch of instances to InProgress.
func (e *Engine) startBatches(tx kv.Tx, rec *deploymentRecord, cfg *DeploymentConfig, now time.Time) {
	size := batchSize(cfg, len(rec.Instances))
	if size <= 0 {
		size = 1
	}
	started := 0
	for i := range rec.Instances {
		if rec.Instances[i].Status == InstancePending && started < size {
			rec.Instances[i].Status = InstanceRunning
			rec.Instances[i].LastUpdatedAt = NewTime(now)
			startEvent(&rec.Instances[i], now)
			started++
		}
	}
}

// startEvent moves the first Pending lifecycle event to InProgress.
func startEvent(inst *InstanceSummary, now time.Time) {
	for i := range inst.LifecycleEvents {
		if inst.LifecycleEvents[i].Status == EventPending {
			inst.LifecycleEvents[i].Status = EventInProgress
			inst.LifecycleEvents[i].StartTime = NewTime(now)
			return
		}
	}
}

// GetDeployment returns a deployment.
func (e *Engine) GetDeployment(deploymentID string) (*Deployment, error) {
	var rec deploymentRecord
	err := e.store.View(func(r kv.Reader) error { return getDeployment(r, deploymentID, &rec) })
	if err != nil {
		return nil, err
	}
	return &rec.Deployment, nil
}

// getDeployment loads a deployment record.
func getDeployment(r kv.Reader, deploymentID string, out *deploymentRecord) error {
	if err := kv.GetJSON(r, bucketDeployments, deploymentID, out); err != nil {
		if err == kv.ErrNotFound {
			return notFound(CodeDeploymentNotFound, "Deployment not found: %s", deploymentID)
		}
		return err
	}
	return nil
}

// ListDeployments lists deployments, newest first, filtered by application
// name, deployment group name and status.
func (e *Engine) ListDeployments(appName, groupName string, statuses []string) ([]Deployment, error) {
	var out []Deployment
	err := e.store.View(func(r kv.Reader) error {
		records, err := kv.ListJSON[deploymentRecord](r, bucketDeployments, "")
		if err != nil {
			return err
		}
		for _, rec := range records {
			d := rec.Deployment
			if appName != "" && d.ApplicationName != appName {
				continue
			}
			if groupName != "" && d.DeploymentGroupName != groupName {
				continue
			}
			if len(statuses) > 0 && !contains(statuses, d.Status) {
				continue
			}
			out = append(out, d)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		ti, tj := out[i].CreateTime, out[j].CreateTime
		if ti != nil && tj != nil && !ti.Equal(tj.Time) {
			return ti.After(tj.Time)
		}
		return out[i].DeploymentId > out[j].DeploymentId
	})
	return out, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// GetDeploymentTarget returns the per-instance state of a deployment.
func (e *Engine) GetDeploymentTarget(deploymentID, instanceID string) (*InstanceSummary, error) {
	var rec deploymentRecord
	err := e.store.View(func(r kv.Reader) error { return getDeployment(r, deploymentID, &rec) })
	if err != nil {
		return nil, err
	}
	for i := range rec.Instances {
		if rec.Instances[i].InstanceId == instanceID {
			return &rec.Instances[i], nil
		}
	}
	return nil, notFound(CodeInstanceNotFound, "Instance %s not part of deployment %s", instanceID, deploymentID)
}

// ListDeploymentInstances lists the instances of a deployment.
func (e *Engine) ListDeploymentInstances(deploymentID string) ([]InstanceSummary, error) {
	var rec deploymentRecord
	err := e.store.View(func(r kv.Reader) error { return getDeployment(r, deploymentID, &rec) })
	if err != nil {
		return nil, err
	}
	sort.Slice(rec.Instances, func(i, j int) bool {
		return rec.Instances[i].InstanceId < rec.Instances[j].InstanceId
	})
	return rec.Instances, nil
}

// PutLifecycleEvent records a lifecycle event reported for an instance of a
// deployment (success or failure with a reason). A failed event fails the
// instance and the deployment.
func (e *Engine) PutLifecycleEvent(deploymentID, instanceID, eventName, status, reason string) (*InstanceSummary, error) {
	e.deployMu.Lock()
	defer e.deployMu.Unlock()
	var out *InstanceSummary
	err := e.store.Update(func(tx kv.Tx) error {
		var rec deploymentRecord
		if err := getDeployment(tx, deploymentID, &rec); err != nil {
			return err
		}
		now := e.now()
		for i := range rec.Instances {
			inst := &rec.Instances[i]
			if inst.InstanceId != instanceID {
				continue
			}
			for j := range inst.LifecycleEvents {
				ev := &inst.LifecycleEvents[j]
				if ev.LifecycleEventName != eventName {
					continue
				}
				switch status {
				case EventSucceeded:
					ev.Status = EventSucceeded
					ev.EndTime = NewTime(now)
					if ev.StartTime != nil {
						ev.Duration = int(now.Sub(ev.StartTime.Time).Milliseconds())
					}
					// Start the next pending event, or finish the instance.
					if j+1 < len(inst.LifecycleEvents) {
						next := &inst.LifecycleEvents[j+1]
						next.Status = EventInProgress
						next.StartTime = NewTime(now)
					} else {
						inst.Status = InstanceSucceeded
					}
				case EventFailed:
					ev.Status = EventFailed
					ev.EndTime = NewTime(now)
					ev.StatusReason = reason
					inst.Status = InstanceFailed
					inst.StatusReason = fmt.Sprintf("Lifecycle event %s failed: %s", eventName, reason)
					failDeployment(&rec, now, inst.StatusReason)
				default:
					return badRequest("Invalid lifecycle event status %s", status)
				}
				inst.LastUpdatedAt = NewTime(now)
				break
			}
			out = inst
			break
		}
		if out == nil {
			return notFound(CodeInstanceNotFound, "Instance %s not part of deployment %s", instanceID, deploymentID)
		}
		return kv.PutJSON(tx, bucketDeployments, deploymentID, rec)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// failDeployment marks a deployment failed.
func failDeployment(rec *deploymentRecord, now time.Time, reason string) {
	d := &rec.Deployment
	if d.Status == DeploymentSucceeded || d.Status == DeploymentFailed || d.Status == DeploymentStopped {
		return
	}
	d.Status = DeploymentFailed
	d.CompleteTime = NewTime(now)
	d.ErrorInformation = &ErrorInformation{Code: "ScriptFailed", Message: reason}
}

// StopDeployment stops an in-progress deployment.
func (e *Engine) StopDeployment(deploymentID string) (*Deployment, error) {
	e.deployMu.Lock()
	defer e.deployMu.Unlock()
	var out *Deployment
	err := e.store.Update(func(tx kv.Tx) error {
		var rec deploymentRecord
		if err := getDeployment(tx, deploymentID, &rec); err != nil {
			return err
		}
		if rec.Status != DeploymentInProgress && rec.Status != DeploymentQueued && rec.Status != DeploymentReady {
			return badRequest("Deployment %s is not in progress", deploymentID)
		}
		now := e.now()
		rec.Status = DeploymentStopped
		rec.CompleteTime = NewTime(now)
		rec.StatusReason = "Deployment stopped by user"
		for i := range rec.Instances {
			if rec.Instances[i].Status == InstancePending || rec.Instances[i].Status == InstanceRunning {
				rec.Instances[i].Status = InstanceFailed
				rec.Instances[i].StatusReason = "Deployment stopped"
				rec.Instances[i].LastUpdatedAt = NewTime(now)
			}
		}
		out = &rec.Deployment
		return kv.PutJSON(tx, bucketDeployments, deploymentID, rec)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// BatchDeployInstance moves the next batch of instances of a deployment to
// InProgress (used by the agent-facing flow when an instance finishes).
func (e *Engine) BatchDeployInstance(deploymentID, instanceID string) error {
	e.deployMu.Lock()
	defer e.deployMu.Unlock()
	return e.store.Update(func(tx kv.Tx) error {
		var rec deploymentRecord
		if err := getDeployment(tx, deploymentID, &rec); err != nil {
			return err
		}
		if rec.Status != DeploymentInProgress {
			return nil
		}
		cfg, err := e.resolveConfig(tx, rec.DeploymentConfigName)
		if err != nil {
			return err
		}
		now := e.now()
		e.startBatches(tx, &rec, cfg, now)
		return kv.PutJSON(tx, bucketDeployments, deploymentID, rec)
	})
}

// Tick advances every in-progress deployment to the current time: instances
// complete their lifecycle events (each event takes one tick), new batches
// start, and deployments finish when every instance is terminal. The server
// calls it periodically.
func (e *Engine) Tick() error {
	e.deployMu.Lock()
	defer e.deployMu.Unlock()
	return e.store.Update(func(tx kv.Tx) error {
		records, err := kv.ListJSON[deploymentRecord](tx, bucketDeployments, "")
		if err != nil {
			return err
		}
		now := e.now()
		for _, rec := range records {
			if rec.Status != DeploymentInProgress {
				continue
			}
			changed := e.advanceDeployment(tx, &rec, now)
			if changed {
				if err := kv.PutJSON(tx, bucketDeployments, rec.DeploymentId, rec); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// advanceDeployment moves a deployment forward to now and returns true when
// anything changed. Each running instance completes its current lifecycle
// event; when a batch is done the next batch starts, respecting the
// deployment configuration's minimum healthy hosts.
func (e *Engine) advanceDeployment(tx kv.Tx, rec *deploymentRecord, now time.Time) bool {
	changed := false
	done := 0
	for i := range rec.Instances {
		inst := &rec.Instances[i]
		switch inst.Status {
		case InstanceSucceeded, InstanceFailed:
			done++
			continue
		case InstanceRunning:
			// Complete the in-progress event.
			for j := range inst.LifecycleEvents {
				ev := &inst.LifecycleEvents[j]
				if ev.Status != EventInProgress {
					continue
				}
				ev.Status = EventSucceeded
				ev.EndTime = NewTime(now)
				if ev.StartTime != nil {
					ev.Duration = int(now.Sub(ev.StartTime.Time).Milliseconds())
				}
				if j+1 < len(inst.LifecycleEvents) {
					next := &inst.LifecycleEvents[j+1]
					next.Status = EventInProgress
					next.StartTime = NewTime(now)
				} else {
					inst.Status = InstanceSucceeded
					done++
				}
				inst.LastUpdatedAt = NewTime(now)
				changed = true
				break
			}
		}
	}
	// Start the next batch when every instance is terminal or running.
	if done < len(rec.Instances) {
		pending := 0
		for i := range rec.Instances {
			if rec.Instances[i].Status == InstancePending {
				pending++
			}
		}
		if pending > 0 {
			running := 0
			for i := range rec.Instances {
				if rec.Instances[i].Status == InstanceRunning {
					running++
				}
			}
			if running == 0 {
				cfg, err := e.resolveConfig(tx, rec.DeploymentConfigName)
				if err == nil {
					e.startBatches(tx, rec, cfg, now)
					changed = true
				}
			}
		}
	}
	// Finish the deployment when every instance is terminal.
	if done == len(rec.Instances) {
		d := &rec.Deployment
		failed := 0
		for i := range rec.Instances {
			if rec.Instances[i].Status == InstanceFailed {
				failed++
			}
		}
		if failed > 0 {
			d.Status = DeploymentFailed
			d.ErrorInformation = &ErrorInformation{Code: "ScriptFailed",
				Message: fmt.Sprintf("%d of %d instances failed", failed, len(rec.Instances))}
		} else {
			d.Status = DeploymentSucceeded
		}
		d.CompleteTime = NewTime(now)
		changed = true
	}
	return changed
}

// BatchGetDeployments returns the deployments with the given IDs.
func (e *Engine) BatchGetDeployments(ids []string) ([]Deployment, error) {
	var out []Deployment
	err := e.store.View(func(r kv.Reader) error {
		for _, id := range ids {
			var rec deploymentRecord
			if err := getDeployment(r, id, &rec); err != nil {
				if IsNotFound(err) {
					continue
				}
				return err
			}
			out = append(out, rec.Deployment)
		}
		return nil
	})
	return out, err
}

// ---------------------------------------------------------------------------
// Revisions
// ---------------------------------------------------------------------------

// revisionKey identifies a revision: the JSON of its location.
func revisionKey(rev *Revision) string {
	if rev == nil {
		return ""
	}
	switch rev.RevisionType {
	case "S3":
		if rev.S3Location != nil {
			return fmt.Sprintf("s3:%s/%s:%s", rev.S3Location.Bucket, rev.S3Location.Key, rev.S3Location.Version)
		}
	case "GitHub":
		if rev.GitHubLocation != nil {
			return fmt.Sprintf("github:%s/%s:%s", rev.GitHubLocation.Account, rev.GitHubLocation.Repository, rev.GitHubLocation.CommitId)
		}
	case "String":
		if rev.String != nil {
			return fmt.Sprintf("string:%s", rev.String.Sha256)
		}
	case "AppSpecContent":
		if rev.AppSpecContent != nil {
			return fmt.Sprintf("appspec:%s", rev.AppSpecContent.Sha256)
		}
	}
	return ""
}

// RegisterApplicationRevision registers a revision for an application.
func (e *Engine) RegisterApplicationRevision(appName string, description *string, rev *Revision) error {
	if rev == nil {
		return badRequest("revision is required")
	}
	key := revisionKey(rev)
	if key == "" {
		return badRequest("The revision location is required")
	}
	return e.store.Update(func(tx kv.Tx) error {
		if _, err := e.resolveApplication(tx, appName); err != nil {
			return err
		}
		info := RevisionInfo{}
		_ = kv.GetJSON(tx, bucketRevisions, appName+"/"+key, &info)
		info.RevisionLocation = toLocation(rev)
		if description != nil {
			info.Description = *description
		}
		info.RegisterTime = NewTime(e.now())
		if info.FirstSeenTime == nil {
			info.FirstSeenTime = info.RegisterTime
		}
		return kv.PutJSON(tx, bucketRevisions, appName+"/"+key, info)
	})
}

// GetApplicationRevision returns a registered revision.
func (e *Engine) GetApplicationRevision(appName string, rev *Revision) (*RevisionInfo, error) {
	key := revisionKey(rev)
	if key == "" {
		return nil, badRequest("The revision location is required")
	}
	var info RevisionInfo
	err := e.store.View(func(r kv.Reader) error {
		if _, err := e.resolveApplication(r, appName); err != nil {
			return err
		}
		if err := kv.GetJSON(r, bucketRevisions, appName+"/"+key, &info); err != nil {
			if err == kv.ErrNotFound {
				return notFound(CodeRevisionNotFound, "Revision not found for application %s", appName)
			}
			return err
		}
		return nil
	})
	return &info, err
}

// ListApplicationRevisions lists the registered revisions of an application.
func (e *Engine) ListApplicationRevisions(appName string) ([]RevisionInfo, error) {
	var out []RevisionInfo
	err := e.store.View(func(r kv.Reader) error {
		if _, err := e.resolveApplication(r, appName); err != nil {
			return err
		}
		var err error
		out, err = kv.ListJSON[RevisionInfo](r, bucketRevisions, appName+"/")
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		ti, tj := out[i].RegisterTime, out[j].RegisterTime
		if ti != nil && tj != nil && !ti.Equal(tj.Time) {
			return ti.After(tj.Time)
		}
		return revisionKeyFromInfo(out[i]) < revisionKeyFromInfo(out[j])
	})
	return out, nil
}

func revisionKeyFromInfo(info RevisionInfo) string {
	rev := fromLocation(info.RevisionLocation)
	return revisionKey(rev)
}

// toLocation converts a Revision to its wire location shape.
func toLocation(rev *Revision) RevisionLocation {
	return RevisionLocation{
		RevisionType:   rev.RevisionType,
		S3Location:     rev.S3Location,
		GitHubLocation: rev.GitHubLocation,
		String:         rev.String,
		AppSpecContent: rev.AppSpecContent,
	}
}

// fromLocation converts a wire location back to a Revision.
func fromLocation(loc RevisionLocation) *Revision {
	return &Revision{
		RevisionType:   loc.RevisionType,
		S3Location:     loc.S3Location,
		GitHubLocation: loc.GitHubLocation,
		String:         loc.String,
		AppSpecContent: loc.AppSpecContent,
	}
}
