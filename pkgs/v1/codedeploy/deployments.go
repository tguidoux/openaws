package codedeploy

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// Deployment group tags that change how OpenCodeDeploy runs deployments
// (there is no CodeDeploy agent: tags select the lifecycle mode).
const (
	// TagLifecycleMode set to LifecycleExternal makes lifecycle events wait
	// for PutLifecycleEventHookExecutionStatus instead of being simulated.
	TagLifecycleMode = "openaws:lifecycle"
	// LifecycleExternal is the TagLifecycleMode value for external hooks.
	LifecycleExternal = "external"
	// TagHookTimeout is the per-event timeout in seconds of external hooks
	// (default DefaultHookTimeout): an external event still in progress after
	// this many seconds fails the deployment.
	TagHookTimeout = "openaws:hook-timeout-seconds"
	// DefaultHookTimeout is the default external hook timeout (the AWS
	// CodeDeploy agent default).
	DefaultHookTimeout = time.Hour
	// maxReadyWaitMinutes is the longest deploymentReadyOption wait (AWS limit).
	maxReadyWaitMinutes = 2880
)

// deploymentRecord is the stored deployment plus its per-instance state.
type deploymentRecord struct {
	Deployment
	// Instances is the per-instance lifecycle state of the deployment.
	Instances []InstanceSummary `json:"instances"`
	// ExternalHooks means lifecycle events advance only through
	// PutLifecycleEventHookExecutionStatus (TagLifecycleMode).
	ExternalHooks bool `json:"externalHooks,omitempty"`
	// HookTimeoutSeconds fails an external event still running after it.
	HookTimeoutSeconds int `json:"hookTimeoutSeconds,omitempty"`
}

// UnmarshalJSON reads deployment records, including those stored before
// v0.6.0 with "deploymentCreator" instead of "creator".
func (r *deploymentRecord) UnmarshalJSON(data []byte) error {
	type plain deploymentRecord
	var aux struct {
		plain
		LegacyCreator string `json:"deploymentCreator"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*r = deploymentRecord(aux.plain)
	if r.Creator == "" && aux.LegacyCreator != "" {
		r.Creator = strings.ToLower(aux.LegacyCreator)
	}
	return nil
}

// putDeployment stores a deployment and keeps the index of active (Ready or
// InProgress) deployments that Tick iterates, so the ticker's cost follows
// the active work rather than the whole deployment history.
func putDeployment(tx kv.Tx, rec *deploymentRecord) error {
	if err := kv.PutJSON(tx, bucketDeployments, rec.DeploymentId, rec); err != nil {
		return err
	}
	if rec.Status == DeploymentReady || rec.Status == DeploymentInProgress {
		return tx.Put(bucketActive, rec.DeploymentId, []byte{1})
	}
	return tx.Delete(bucketActive, rec.DeploymentId)
}

// activeDeployments loads the indexed active deployments, dropping index
// entries whose deployment is gone or finished.
func activeDeployments(tx kv.Tx) ([]deploymentRecord, error) {
	entries, err := tx.List(bucketActive, "")
	if err != nil {
		return nil, err
	}
	var out []deploymentRecord
	for _, entry := range entries {
		var rec deploymentRecord
		err := kv.GetJSON(tx, bucketDeployments, entry.Key, &rec)
		if err == kv.ErrNotFound || (err == nil && rec.Status != DeploymentReady && rec.Status != DeploymentInProgress) {
			if err := tx.Delete(bucketActive, entry.Key); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, nil
}

// HookExecutionID is the lifecycleEventHookExecutionId of an instance's
// lifecycle event: "<instanceId>/<lifecycleEventName>".
func HookExecutionID(instanceID, eventName string) string {
	return instanceID + "/" + eventName
}

// parseHookExecutionID splits a lifecycleEventHookExecutionId.
func parseHookExecutionID(id string) (instanceID, eventName string, ok bool) {
	i := strings.LastIndex(id, "/")
	if i <= 0 || i == len(id)-1 {
		return "", "", false
	}
	return id[:i], id[i+1:], true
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
	// AutoApprove (openaws extension "autoApprove") starts a deployment of a
	// gated group immediately instead of waiting in Ready. The server only
	// accepts it from callers allowed codedeploy:ContinueDeployment on the
	// group.
	AutoApprove bool
	// Caller is the principal creating the deployment (CreatedBy and, with
	// AutoApprove, ApprovedBy). It is never read from the request body.
	Caller string `json:"-"`
}

// lifecycleEvents is the ordered list of lifecycle events of an in-place
// deployment.
var lifecycleEvents = []string{
	EventApplicationStop, EventDownloadBundle, EventBeforeInstall, EventInstall,
	EventAfterInstall, EventApplicationStart, EventValidateService,
}

// CreateDeployment deploys a revision to a deployment group. Each selected
// instance gets the full lifecycle event list, and the deployment progresses
// with the deployment configuration's minimum healthy hosts. When the group's
// deploymentReadyOption is STOP_DEPLOYMENT the deployment waits in Ready
// until ContinueDeployment (approval); otherwise it starts immediately.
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
		rec, err := e.newDeploymentRecord(tx, group, in, CreatorUser, now)
		if err != nil {
			return err
		}
		out = &rec.Deployment
		return putDeployment(tx, rec)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// newDeploymentRecord builds a deployment of group. User deployments honor
// the group's approval gate; rollbacks start immediately.
func (e *Engine) newDeploymentRecord(tx kv.Tx, group *DeploymentGroup, in DeploymentInput, creator string, now time.Time) (*deploymentRecord, error) {
	configName := in.DeploymentConfigName
	if configName == "" {
		configName = group.DeploymentConfigName
	}
	if configName == "" {
		configName = ConfigAllAtOnce
	}
	cfg, err := e.resolveConfig(tx, configName)
	if err != nil {
		return nil, err
	}
	rec := &deploymentRecord{Instances: []InstanceSummary{}}
	d := &rec.Deployment
	d.DeploymentId = newID("d-")
	d.ApplicationName = group.ApplicationName
	d.DeploymentGroupName = group.DeploymentGroupName
	d.DeploymentConfigName = configName
	d.Creator = creator
	if creator == CreatorUser {
		d.CreatedBy = in.Caller
	}
	d.DeploymentType = "IN_PLACE"
	d.Revision = in.Revision
	d.CreateTime = NewTime(now)
	d.Description = deref(in.Description)
	d.IgnoreApplicationStopFailures = in.IgnoreApplicationStopFailures
	d.FileExistsBehavior = in.FileExistsBehavior
	d.AutoRollbackConfiguration = in.AutoRollbackConfiguration
	if d.AutoRollbackConfiguration == nil {
		d.AutoRollbackConfiguration = group.AutoRollbackConfiguration
	}
	d.UpdateOutdatedInstancesOnly = in.UpdateOutdatedInstancesOnly
	d.TargetInstances = in.TargetInstances
	d.DeploymentStyle = &DeploymentStyle{DeploymentType: "IN_PLACE", DeploymentOption: "WITHOUT_TRAFFIC_CONTROL"}

	tags := map[string]string{}
	if err := kv.GetJSON(tx, bucketTags, e.GroupArn(group.ApplicationName, group.DeploymentGroupName), &tags); err != nil && err != kv.ErrNotFound {
		return nil, err
	}
	rec.ExternalHooks = tags[TagLifecycleMode] == LifecycleExternal
	rec.HookTimeoutSeconds = int(DefaultHookTimeout.Seconds())
	if v, err := strconv.Atoi(tags[TagHookTimeout]); err == nil && v > 0 {
		rec.HookTimeoutSeconds = v
	}

	for _, inst := range e.groupInstances(tx, group) {
		rec.Instances = append(rec.Instances, InstanceSummary{
			DeploymentId:    d.DeploymentId,
			InstanceId:      inst.InstanceId,
			Status:          InstancePending,
			LastUpdatedAt:   NewTime(now),
			LifecycleEvents: pendingEvents(now),
		})
	}

	var ready *DeploymentReadyOption
	if group.BlueGreenDeploymentConfiguration != nil {
		ready = group.BlueGreenDeploymentConfiguration.DeploymentReadyOption
	}
	switch {
	case creator != CreatorUser:
		// Rollbacks skip the approval gate.
	case ready.gated() && in.AutoApprove:
		d.ApprovalMode = ApprovalAutoDeployment
		d.ApprovedBy = in.Caller
	case ready.gated():
		d.Status = DeploymentReady
		d.StatusReason = "Waiting for approval (ContinueDeployment)"
		if ready.WaitTimeInMinutes > 0 {
			d.ReadyUntil = NewTime(now.Add(time.Duration(ready.WaitTimeInMinutes) * time.Minute))
		}
		return rec, nil
	case ready != nil && ready.ActionOnTimeout == ReadyActionContinue:
		d.ApprovalMode = ApprovalAutoGroup
	}
	d.Status = DeploymentInProgress
	d.StartTime = NewTime(now)
	e.startBatches(tx, rec, cfg, now)
	return rec, nil
}

// ContinueDeployment approves a deployment waiting in Ready
// (deploymentWaitType READY_WAIT, the default): it starts its first batch.
// approvedBy is the approving principal, recorded with ApprovalManual.
func (e *Engine) ContinueDeployment(deploymentID, waitType, approvedBy string) (*Deployment, error) {
	if waitType != "" && waitType != "READY_WAIT" {
		return nil, badRequest("Unsupported deploymentWaitType %s: OpenCodeDeploy only waits with READY_WAIT", waitType)
	}
	e.deployMu.Lock()
	defer e.deployMu.Unlock()
	var out *Deployment
	err := e.store.Update(func(tx kv.Tx) error {
		var rec deploymentRecord
		if err := getDeployment(tx, deploymentID, &rec); err != nil {
			return err
		}
		if rec.Status != DeploymentReady {
			return &Error{Code: CodeNotReady, Message: fmt.Sprintf("Deployment %s is not in a ready state (%s)", deploymentID, rec.Status)}
		}
		cfg, err := e.resolveConfig(tx, rec.DeploymentConfigName)
		if err != nil {
			return err
		}
		now := e.now()
		rec.Status = DeploymentInProgress
		rec.StatusReason = ""
		rec.StartTime = NewTime(now)
		rec.ReadyUntil = nil
		rec.ApprovalMode = ApprovalManual
		rec.ApprovedBy = approvedBy
		e.startBatches(tx, &rec, cfg, now)
		out = &rec.Deployment
		return putDeployment(tx, &rec)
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

// ListDeploymentsAwaitingApproval returns every deployment waiting for
// approval (Ready), across all applications, from the index of active
// deployments (no scan of the deployment history). The deployments that stop
// soonest come first, then the oldest.
func (e *Engine) ListDeploymentsAwaitingApproval() ([]Deployment, error) {
	var out []Deployment
	err := e.store.View(func(r kv.Reader) error {
		entries, err := r.List(bucketActive, "")
		if err != nil {
			return err
		}
		for _, entry := range entries {
			var rec deploymentRecord
			if err := kv.GetJSON(r, bucketDeployments, entry.Key, &rec); err != nil {
				if err == kv.ErrNotFound {
					continue // stale index entry, dropped by the next Tick
				}
				return err
			}
			if rec.Status == DeploymentReady {
				out = append(out, rec.Deployment)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		ui, uj := out[i].ReadyUntil, out[j].ReadyUntil
		switch {
		case ui != nil && uj != nil && !ui.Equal(uj.Time):
			return ui.Before(uj.Time)
		case (ui == nil) != (uj == nil):
			return ui != nil
		}
		ti, tj := out[i].CreateTime, out[j].CreateTime
		if ti != nil && tj != nil && !ti.Equal(tj.Time) {
			return ti.Before(tj.Time)
		}
		return out[i].DeploymentId < out[j].DeploymentId
	})
	return out, nil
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
			if len(statuses) > 0 && !slices.Contains(statuses, d.Status) {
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
// instance and the deployment. For external-hook deployments only the event
// in progress can be reported, and the deployment finishes as soon as its
// last event is reported.
func (e *Engine) PutLifecycleEvent(deploymentID, instanceID, eventName, status, reason string) (*InstanceSummary, error) {
	e.deployMu.Lock()
	defer e.deployMu.Unlock()
	var out *InstanceSummary
	err := e.store.Update(func(tx kv.Tx) error {
		var rec deploymentRecord
		if err := getDeployment(tx, deploymentID, &rec); err != nil {
			return err
		}
		if rec.Status != DeploymentInProgress {
			return &Error{Code: CodeAlreadyCompleted, Message: fmt.Sprintf("Deployment %s is not in progress (%s)", deploymentID, rec.Status)}
		}
		now := e.now()
		var inst *InstanceSummary
		for i := range rec.Instances {
			if rec.Instances[i].InstanceId == instanceID {
				inst = &rec.Instances[i]
				break
			}
		}
		if inst == nil {
			return notFound(CodeInstanceNotFound, "Instance %s not part of deployment %s", instanceID, deploymentID)
		}
		found := false
		for j := range inst.LifecycleEvents {
			ev := &inst.LifecycleEvents[j]
			if ev.LifecycleEventName != eventName {
				continue
			}
			found = true
			if rec.ExternalHooks && ev.Status != EventInProgress {
				return badRequest("Lifecycle event %s of instance %s is %s, not InProgress", eventName, instanceID, ev.Status)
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
				if reason == "" {
					reason = "reported Failed by the lifecycle hook"
				}
				failEvent(inst, ev, now, reason)
			default:
				return badRequest("Invalid lifecycle event status %s", status)
			}
			inst.LastUpdatedAt = NewTime(now)
			break
		}
		if !found {
			return badRequest("Unknown lifecycle event %s", eventName)
		}
		out = inst
		if inst.Status == InstanceFailed {
			e.failDeployment(tx, &rec, now, inst.StatusReason)
		} else if rec.ExternalHooks {
			e.advanceDeployment(tx, &rec, now)
		}
		return putDeployment(tx, &rec)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// PutLifecycleEventHookExecution is PutLifecycleEvent addressed by a
// lifecycleEventHookExecutionId ("<instanceId>/<lifecycleEventName>").
func (e *Engine) PutLifecycleEventHookExecution(deploymentID, hookExecutionID, status, reason string) (*InstanceSummary, error) {
	instanceID, eventName, ok := parseHookExecutionID(hookExecutionID)
	if !ok {
		return nil, &Error{Code: CodeInvalidHookExecutionID,
			Message: fmt.Sprintf("Invalid lifecycleEventHookExecutionId %q: expected <targetId>/<lifecycleEventName>", hookExecutionID)}
	}
	return e.PutLifecycleEvent(deploymentID, instanceID, eventName, status, reason)
}

// failEvent fails a lifecycle event and its instance.
func failEvent(inst *InstanceSummary, ev *LifecycleEvent, now time.Time, reason string) {
	ev.Status = EventFailed
	ev.EndTime = NewTime(now)
	if ev.StartTime != nil {
		ev.Duration = int(now.Sub(ev.StartTime.Time).Milliseconds())
	}
	ev.StatusReason = reason
	inst.Status = InstanceFailed
	inst.StatusReason = fmt.Sprintf("Lifecycle event %s failed: %s", ev.LifecycleEventName, reason)
	inst.LastUpdatedAt = NewTime(now)
}

// failDeployment marks a deployment failed, fails its unfinished instances
// and, when its auto-rollback configuration has DEPLOYMENT_FAILURE, starts a
// rollback deployment.
func (e *Engine) failDeployment(tx kv.Tx, rec *deploymentRecord, now time.Time, reason string) {
	d := &rec.Deployment
	if d.Status == DeploymentSucceeded || d.Status == DeploymentFailed || d.Status == DeploymentStopped {
		return
	}
	d.Status = DeploymentFailed
	d.CompleteTime = NewTime(now)
	d.ErrorInformation = &ErrorInformation{Code: "ScriptFailed", Message: reason}
	for i := range rec.Instances {
		inst := &rec.Instances[i]
		if inst.Status == InstancePending || inst.Status == InstanceRunning {
			inst.Status = InstanceFailed
			inst.StatusReason = "Deployment failed"
			inst.LastUpdatedAt = NewTime(now)
		}
	}
	if d.AutoRollbackConfiguration.triggers(RollbackOnFailure) {
		e.rollback(tx, rec, now)
	}
}

// rollback starts a deployment of the group's last successful revision and
// links it to rec through rollbackInfo. Rollback deployments never roll back
// themselves.
func (e *Engine) rollback(tx kv.Tx, rec *deploymentRecord, now time.Time) {
	d := &rec.Deployment
	if d.Creator == CreatorRollback {
		return
	}
	info := &RollbackInfo{}
	d.RollbackInfo = info
	previous, err := e.lastSuccessfulRevision(tx, d.ApplicationName, d.DeploymentGroupName, d.DeploymentId)
	if err != nil || previous == nil {
		info.RollbackMessage = "No previous successful revision to roll back to"
		return
	}
	group, err := e.resolveGroup(tx, d.ApplicationName, d.DeploymentGroupName)
	if err != nil {
		info.RollbackMessage = "Rollback failed: " + err.Error()
		return
	}
	rb, err := e.newDeploymentRecord(tx, group, DeploymentInput{
		Revision:             previous,
		DeploymentConfigName: d.DeploymentConfigName,
		Description:          strPtr("Automatic rollback of " + d.DeploymentId),
	}, CreatorRollback, now)
	if err == nil {
		rb.RollbackInfo = &RollbackInfo{RollbackTriggeringDeploymentId: d.DeploymentId}
		err = putDeployment(tx, rb)
	}
	if err != nil {
		info.RollbackMessage = "Rollback failed: " + err.Error()
		return
	}
	info.RollbackDeploymentId = rb.DeploymentId
	info.RollbackMessage = "Automatic rollback to the last successful revision started"
}

// lastSuccessfulRevision returns the revision of the group's most recent
// succeeded deployment other than exclude, or nil.
func (e *Engine) lastSuccessfulRevision(r kv.Reader, appName, groupName, exclude string) (*Revision, error) {
	records, err := kv.ListJSON[deploymentRecord](r, bucketDeployments, "")
	if err != nil {
		return nil, err
	}
	var best *Deployment
	for i := range records {
		d := &records[i].Deployment
		if d.ApplicationName != appName || d.DeploymentGroupName != groupName ||
			d.DeploymentId == exclude || d.Status != DeploymentSucceeded || d.CompleteTime == nil {
			continue
		}
		if best == nil || d.CompleteTime.After(best.CompleteTime.Time) {
			best = d
		}
	}
	if best == nil {
		return nil, nil
	}
	return best.Revision, nil
}

func strPtr(s string) *string { return &s }

// StopDeployment stops a Ready (rejected) or in-progress deployment. An
// in-progress deployment whose auto-rollback configuration has
// DEPLOYMENT_STOP_ON_REQUEST rolls back.
func (e *Engine) StopDeployment(deploymentID string) (*Deployment, error) {
	e.deployMu.Lock()
	defer e.deployMu.Unlock()
	var out *Deployment
	err := e.store.Update(func(tx kv.Tx) error {
		var rec deploymentRecord
		if err := getDeployment(tx, deploymentID, &rec); err != nil {
			return err
		}
		wasRunning := rec.Status == DeploymentInProgress
		reason := "Deployment stopped by user"
		if rec.Status == DeploymentReady {
			reason = "Deployment rejected: stopped before approval"
		}
		if err := stopDeployment(&rec, e.now(), reason); err != nil {
			return err
		}
		if wasRunning && rec.AutoRollbackConfiguration.triggers(RollbackOnStopOnRequest) {
			e.rollback(tx, &rec, e.now())
		}
		out = &rec.Deployment
		return putDeployment(tx, &rec)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// stopDeployment marks a deployment stopped and fails its unfinished
// instances.
func stopDeployment(rec *deploymentRecord, now time.Time, reason string) error {
	if rec.Status != DeploymentInProgress && rec.Status != DeploymentQueued && rec.Status != DeploymentReady {
		return badRequest("Deployment %s is not in progress", rec.DeploymentId)
	}
	rec.Status = DeploymentStopped
	rec.CompleteTime = NewTime(now)
	rec.StatusReason = reason
	rec.ReadyUntil = nil
	for i := range rec.Instances {
		if rec.Instances[i].Status == InstancePending || rec.Instances[i].Status == InstanceRunning {
			rec.Instances[i].Status = InstanceFailed
			rec.Instances[i].StatusReason = "Deployment stopped"
			rec.Instances[i].LastUpdatedAt = NewTime(now)
		}
	}
	return nil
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
		return putDeployment(tx, &rec)
	})
}

// Tick advances every in-progress deployment to the current time: simulated
// instances complete their lifecycle events (each event takes one tick),
// external-hook events that ran past their timeout fail, new batches start,
// and deployments finish when every instance is terminal. Ready deployments
// past their approval wait are stopped. The server calls it periodically.
func (e *Engine) Tick() error {
	e.deployMu.Lock()
	defer e.deployMu.Unlock()
	return e.store.Update(func(tx kv.Tx) error {
		records, err := activeDeployments(tx)
		if err != nil {
			return err
		}
		now := e.now()
		for _, rec := range records {
			changed := false
			switch rec.Status {
			case DeploymentReady:
				if rec.ReadyUntil != nil && !now.Before(rec.ReadyUntil.Time) {
					changed = stopDeployment(&rec, now, "Approval wait timed out") == nil
				}
			case DeploymentInProgress:
				if rec.ExternalHooks {
					changed = e.expireHooks(tx, &rec, now)
				}
				if rec.Status == DeploymentInProgress && e.advanceDeployment(tx, &rec, now) {
					changed = true
				}
			}
			if changed {
				if err := putDeployment(tx, &rec); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// expireHooks fails the external lifecycle events running longer than the
// deployment's hook timeout, and the deployment with them.
func (e *Engine) expireHooks(tx kv.Tx, rec *deploymentRecord, now time.Time) bool {
	timeout := time.Duration(rec.HookTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = DefaultHookTimeout
	}
	for i := range rec.Instances {
		inst := &rec.Instances[i]
		if inst.Status != InstanceRunning {
			continue
		}
		for j := range inst.LifecycleEvents {
			ev := &inst.LifecycleEvents[j]
			if ev.Status == EventInProgress && ev.StartTime != nil && now.Sub(ev.StartTime.Time) >= timeout {
				failEvent(inst, ev, now, fmt.Sprintf("no status reported within %s", timeout))
				e.failDeployment(tx, rec, now, inst.StatusReason)
				return true
			}
		}
	}
	return false
}

// advanceDeployment moves a deployment forward to now and returns true when
// anything changed. Each running simulated instance completes its current
// lifecycle event (external-hook instances wait for their reports); when a
// batch is done the next batch starts, respecting the deployment
// configuration's minimum healthy hosts.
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
			if rec.ExternalHooks {
				continue
			}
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
		failed := 0
		for i := range rec.Instances {
			if rec.Instances[i].Status == InstanceFailed {
				failed++
			}
		}
		if failed > 0 {
			e.failDeployment(tx, rec, now, fmt.Sprintf("%d of %d instances failed", failed, len(rec.Instances)))
		} else {
			rec.Status = DeploymentSucceeded
			rec.CompleteTime = NewTime(now)
		}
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
