package handlers

import (
	"context"
	"errors"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/protocol"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
)

// dashboardError maps engine errors of the dashboard API to CloudWatch
// errors (InvalidParameterInput with DashboardValidationMessages,
// ResourceNotFound as DashboardNotFoundError).
func dashboardError(err error) *protocol.Error {
	var ve *cloudwatch.DashboardValidationError
	if errors.As(err, &ve) {
		msgs := make([]protocol.DashboardValidationMessage, len(ve.Messages))
		for i, m := range ve.Messages {
			msgs[i] = protocol.DashboardValidationMessage{DataPath: m.DataPath, Message: m.Message}
		}
		return protocol.DashboardInvalidInput(msgs)
	}
	var ae *cloudwatch.APIError
	if errors.As(err, &ae) && ae.Code == cloudwatch.CodeResourceNotFound {
		return protocol.DashboardNotFound(ae.Msg)
	}
	return alarmError(err)
}

func (h *Handler) putDashboard(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.PutDashboardInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if _, err := h.engine.PutDashboard(h.account(ctx), in.DashboardName, []byte(in.DashboardBody), PrincipalFrom(ctx)); err != nil {
		return nil, dashboardError(err)
	}
	return &protocol.PutDashboardOutput{DashboardValidationMessages: []protocol.DashboardValidationMessage{}}, nil
}

func (h *Handler) getDashboard(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.GetDashboardInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	account := h.account(ctx)
	d, err := h.engine.GetDashboard(account, in.DashboardName)
	if err != nil {
		return nil, dashboardError(err)
	}
	return &protocol.GetDashboardOutput{DashboardArn: cloudwatch.DashboardARN(account, d.Name), DashboardBody: string(d.Body), DashboardName: d.Name}, nil
}

func (h *Handler) listDashboards(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.ListDashboardsInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	account := h.account(ctx)
	list, next, err := h.engine.ListDashboards(account, in.DashboardNamePrefix, in.NextToken, 0)
	if err != nil {
		return nil, dashboardError(err)
	}
	out := &protocol.ListDashboardsOutput{DashboardEntries: []protocol.DashboardEntry{}, NextToken: next}
	for _, d := range list {
		out.DashboardEntries = append(out.DashboardEntries, protocol.DashboardEntry{
			DashboardName: d.Name, DashboardArn: cloudwatch.DashboardARN(account, d.Name),
			LastModified: protocol.Timestamp{Time: d.LastModified}, Size: d.Size(),
		})
	}
	return out, nil
}

func (h *Handler) deleteDashboards(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.DeleteDashboardsInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if err := h.engine.DeleteDashboards(h.account(ctx), in.DashboardNames); err != nil {
		return nil, dashboardError(err)
	}
	return &protocol.EmptyOutput{}, nil
}
