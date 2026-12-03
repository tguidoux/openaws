package handlers

import (
	"context"
	"encoding/json"

	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
)

// decode unmarshals an action body into out.
func decode(body json.RawMessage, out any) *APIError {
	if len(body) == 0 {
		return nil
	}
	if err := CheckMembers(body); err != nil {
		return &APIError{Code: "InvalidActionException", Message: "Invalid request body: " + err.Error(), Status: 400}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return &APIError{Code: "InvalidActionException", Message: "Invalid request body", Status: 400}
	}
	return nil
}

// toAPIError converts a domain error to the wire shape.
func toAPIError(err error) *APIError {
	e := codedeploy.AsError(err)
	status := 400
	switch e.Code {
	case codedeploy.CodeInternal:
		status = 500
	case codedeploy.CodeNotFound, codedeploy.CodeGroupNotFound, codedeploy.CodeConfigNotFound,
		codedeploy.CodeDeploymentNotFound, codedeploy.CodeInstanceNotFound, codedeploy.CodeRevisionNotFound:
		status = 400
	}
	return &APIError{Code: e.Code, Message: e.Message, Status: status}
}

// ---------------------------------------------------------------------------
// Applications
// ---------------------------------------------------------------------------

func (h *Handler) createApplication(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		ApplicationName string
		Description     *string
		Tags            codedeploy.Tags
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	app, err := h.engine.CreateApplication(codedeploy.ApplicationInput{
		ApplicationName: in.ApplicationName,
		Description:     in.Description,
		Tags:            in.Tags,
	})
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{"applicationId": app.ApplicationId}, nil
}

func (h *Handler) getApplication(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct{ ApplicationName string }
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	app, err := h.engine.GetApplication(in.ApplicationName)
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{"application": applicationInfo(app)}, nil
}

// applicationInfo is the AWS ApplicationInfo shape of an application.
func applicationInfo(app *codedeploy.Application) map[string]any {
	return map[string]any{
		"applicationId":   app.ApplicationId,
		"applicationName": app.ApplicationName,
		"createTime":      app.CreatedAt,
		"linkedToGitHub":  app.LinkedToGitHub,
		"computePlatform": "Server",
	}
}

func (h *Handler) updateApplication(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		ApplicationName string
		NewDescription  *string
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	if _, err := h.engine.UpdateApplication(in.ApplicationName, in.NewDescription); err != nil {
		return nil, toAPIError(err)
	}
	return nil, nil
}

func (h *Handler) deleteApplication(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct{ ApplicationName string }
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	if err := h.engine.DeleteApplication(in.ApplicationName); err != nil {
		return nil, toAPIError(err)
	}
	return nil, nil
}

func (h *Handler) listApplications(_ context.Context, _ json.RawMessage) (any, *APIError) {
	apps, err := h.engine.ListApplications()
	if err != nil {
		return nil, toAPIError(err)
	}
	names := make([]string, 0, len(apps))
	for _, a := range apps {
		names = append(names, a.ApplicationName)
	}
	return map[string]any{"applications": names}, nil
}

// ---------------------------------------------------------------------------
// Deployment groups
// ---------------------------------------------------------------------------

func (h *Handler) createDeploymentGroup(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in codedeploy.GroupInput
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	group, err := h.engine.CreateDeploymentGroup(in)
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{"deploymentGroupId": group.DeploymentGroupId}, nil
}

func (h *Handler) getDeploymentGroup(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		ApplicationName     string
		DeploymentGroupName string
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	group, err := h.engine.GetDeploymentGroup(in.ApplicationName, in.DeploymentGroupName)
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{"deploymentGroupInfo": group}, nil
}

func (h *Handler) updateDeploymentGroup(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		codedeploy.GroupInput
		CurrentDeploymentGroupName string
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	name := in.CurrentDeploymentGroupName
	if name == "" {
		name = in.DeploymentGroupName
	}
	if _, err := h.engine.UpdateDeploymentGroup(in.ApplicationName, name, &in.GroupInput); err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{}, nil
}

func (h *Handler) deleteDeploymentGroup(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		ApplicationName     string
		DeploymentGroupName string
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	if err := h.engine.DeleteDeploymentGroup(in.ApplicationName, in.DeploymentGroupName); err != nil {
		return nil, toAPIError(err)
	}
	return nil, nil
}

func (h *Handler) listDeploymentGroups(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct{ ApplicationName string }
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	groups, err := h.engine.ListDeploymentGroups(in.ApplicationName)
	if err != nil {
		return nil, toAPIError(err)
	}
	names := make([]string, 0, len(groups))
	for _, g := range groups {
		names = append(names, g.DeploymentGroupName)
	}
	return map[string]any{"applicationName": in.ApplicationName, "deploymentGroups": names}, nil
}

// ---------------------------------------------------------------------------
// Deployment configurations
// ---------------------------------------------------------------------------

func (h *Handler) createDeploymentConfig(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in codedeploy.ConfigInput
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	cfg, err := h.engine.CreateDeploymentConfig(in)
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{"deploymentConfigId": cfg.DeploymentConfigId}, nil
}

func (h *Handler) getDeploymentConfig(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct{ DeploymentConfigName string }
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	cfg, err := h.engine.GetDeploymentConfig(in.DeploymentConfigName)
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{"deploymentConfigInfo": cfg}, nil
}

func (h *Handler) deleteDeploymentConfig(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct{ DeploymentConfigName string }
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	if err := h.engine.DeleteDeploymentConfig(in.DeploymentConfigName); err != nil {
		return nil, toAPIError(err)
	}
	return nil, nil
}

func (h *Handler) listDeploymentConfigs(_ context.Context, _ json.RawMessage) (any, *APIError) {
	configs, err := h.engine.ListDeploymentConfigs()
	if err != nil {
		return nil, toAPIError(err)
	}
	names := make([]string, 0, len(configs))
	for _, c := range configs {
		names = append(names, c.DeploymentConfigName)
	}
	return map[string]any{"deploymentConfigsList": names}, nil
}

// ---------------------------------------------------------------------------
// Deployments
// ---------------------------------------------------------------------------

// createDeployment creates a deployment. With OpenIAM, a request asking for
// autoApprove (member or AutoApproveHeader) was also authorized for
// codedeploy:ContinueDeployment on the group (see iam_authorizer.go).
func (h *Handler) createDeployment(ctx context.Context, body json.RawMessage) (any, *APIError) {
	var in codedeploy.DeploymentInput
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	in.AutoApprove = in.AutoApprove || autoApproveFromContext(ctx)
	in.Caller = Caller(ctx)
	d, err := h.engine.CreateDeployment(in)
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{"deploymentId": d.DeploymentId}, nil
}

func (h *Handler) getDeployment(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct{ DeploymentId string }
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	d, err := h.engine.GetDeployment(in.DeploymentId)
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{"deploymentInfo": d}, nil
}

func (h *Handler) stopDeployment(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct{ DeploymentId string }
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	d, err := h.engine.StopDeployment(in.DeploymentId)
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{"status": "Succeeded", "statusMessage": d.StatusReason}, nil
}

func (h *Handler) listDeployments(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		ApplicationName     string
		DeploymentGroupName string
		IncludeOnlyStatuses []string
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	deployments, err := h.engine.ListDeployments(in.ApplicationName, in.DeploymentGroupName, in.IncludeOnlyStatuses)
	if err != nil {
		return nil, toAPIError(err)
	}
	ids := make([]string, 0, len(deployments))
	for _, d := range deployments {
		ids = append(ids, d.DeploymentId)
	}
	return map[string]any{"deployments": ids}, nil
}

func (h *Handler) batchGetDeployments(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct{ DeploymentIds []string }
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	deployments, err := h.engine.BatchGetDeployments(in.DeploymentIds)
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{"deploymentsInfo": deployments}, nil
}

func (h *Handler) getDeploymentTarget(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		DeploymentId string
		TargetId     string
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	summary, err := h.engine.GetDeploymentTarget(in.DeploymentId, in.TargetId)
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{"deploymentTarget": map[string]any{
		"deploymentTargetType": "InstanceTarget",
		"instanceTarget": &codedeploy.InstanceTarget{
			DeploymentId:    summary.DeploymentId,
			TargetId:        summary.InstanceId,
			LifecycleEvents: summary.LifecycleEvents,
			Status:          summary.Status,
			StatusReason:    summary.StatusReason,
			LastUpdatedAt:   summary.LastUpdatedAt,
		},
	}}, nil
}

func (h *Handler) listDeploymentTargets(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct{ DeploymentId string }
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	instances, err := h.engine.ListDeploymentInstances(in.DeploymentId)
	if err != nil {
		return nil, toAPIError(err)
	}
	ids := make([]string, 0, len(instances))
	for _, i := range instances {
		ids = append(ids, i.InstanceId)
	}
	return map[string]any{"targetIds": ids}, nil
}

func (h *Handler) listDeploymentInstances(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct{ DeploymentId string }
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	instances, err := h.engine.ListDeploymentInstances(in.DeploymentId)
	if err != nil {
		return nil, toAPIError(err)
	}
	ids := make([]string, 0, len(instances))
	for _, i := range instances {
		ids = append(ids, i.InstanceId)
	}
	return map[string]any{"instancesList": ids}, nil
}

func (h *Handler) continueDeployment(ctx context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		DeploymentId       string
		DeploymentWaitType string
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	if _, err := h.engine.ContinueDeployment(in.DeploymentId, in.DeploymentWaitType, Caller(ctx)); err != nil {
		return nil, toAPIError(err)
	}
	return nil, nil
}

// putLifecycleEventHookExecutionStatus records a hook result. The AWS shape
// addresses the event with lifecycleEventHookExecutionId
// ("<targetId>/<lifecycleEventName>", see GetDeploymentTarget); the older
// OpenCodeDeploy shape (targetId + lifecycleEventName) is still accepted.
func (h *Handler) putLifecycleEventHookExecutionStatus(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		DeploymentId                  string
		LifecycleEventHookExecutionId string
		TargetId                      string
		LifecycleEventName            string
		Status                        string
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	hookID := in.LifecycleEventHookExecutionId
	if hookID == "" {
		hookID = codedeploy.HookExecutionID(in.TargetId, in.LifecycleEventName)
	}
	summary, err := h.engine.PutLifecycleEventHookExecution(in.DeploymentId, hookID, in.Status, "")
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{
		"lifecycleEventHookExecutionId": hookID,
		"lifecycleEvents":               summary.LifecycleEvents,
	}, nil
}

// ---------------------------------------------------------------------------
// Revisions
// ---------------------------------------------------------------------------

func (h *Handler) registerApplicationRevision(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		ApplicationName string
		Description     *string
		Revision        *codedeploy.Revision
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	if err := h.engine.RegisterApplicationRevision(in.ApplicationName, in.Description, in.Revision); err != nil {
		return nil, toAPIError(err)
	}
	return nil, nil
}

func (h *Handler) getApplicationRevision(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		ApplicationName string
		Revision        *codedeploy.Revision
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	info, err := h.engine.GetApplicationRevision(in.ApplicationName, in.Revision)
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{
		"applicationName": in.ApplicationName,
		"revision":        info.RevisionLocation,
		"revisionInfo": map[string]any{
			"description":   info.Description,
			"registerTime":  info.RegisterTime,
			"firstUsedTime": info.FirstSeenTime,
		},
	}, nil
}

func (h *Handler) listApplicationRevisions(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct{ ApplicationName string }
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	revisions, err := h.engine.ListApplicationRevisions(in.ApplicationName)
	if err != nil {
		return nil, toAPIError(err)
	}
	locations := make([]codedeploy.RevisionLocation, 0, len(revisions))
	for _, r := range revisions {
		locations = append(locations, r.RevisionLocation)
	}
	return map[string]any{"revisions": locations}, nil
}

// ---------------------------------------------------------------------------
// Tags
// ---------------------------------------------------------------------------

func (h *Handler) tagResource(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		ResourceArn string
		Tags        codedeploy.Tags
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	if err := h.engine.TagResource(in.ResourceArn, in.Tags); err != nil {
		return nil, toAPIError(err)
	}
	return nil, nil
}

func (h *Handler) untagResource(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct {
		ResourceArn string
		TagKeys     []string
	}
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	if err := h.engine.UntagResource(in.ResourceArn, in.TagKeys); err != nil {
		return nil, toAPIError(err)
	}
	return nil, nil
}

func (h *Handler) listTagsForResource(_ context.Context, body json.RawMessage) (any, *APIError) {
	var in struct{ ResourceArn string }
	if apiErr := decode(body, &in); apiErr != nil {
		return nil, apiErr
	}
	tags, err := h.engine.ListTagsForResource(in.ResourceArn)
	if err != nil {
		return nil, toAPIError(err)
	}
	return map[string]any{"Tags": codedeploy.Tags(tags).List()}, nil
}
