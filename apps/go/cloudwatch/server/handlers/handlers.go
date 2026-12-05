// Package handlers implements the CloudWatch API actions supported by
// OpenCloudWatch (metrics: PutMetricData, ListMetrics, GetMetricData,
// GetMetricStatistics; metric alarms: PutMetricAlarm, DescribeAlarms, ...;
// tags; dashboards: PutDashboard, GetDashboard, ListDashboards,
// DeleteDashboards) on top of the domain engine (pkgs/v1/cloudwatch).
// Wire formats (Query, JSON 1.0, RPCv2 CBOR) are handled by the protocol
// package; health, metrics, auth and the web UI come from the shared openaws
// server components (pkgs/v1/server).
package handlers

import (
	"context"
	"errors"
	"net/http"

	cwmetrics "github.com/tguidoux/openaws/apps/go/cloudwatch/server/metrics"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/protocol"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

// MaxRequestBodySize is the CloudWatch request size limit (PutMetricData accepts up to 1 MB).
const MaxRequestBodySize = 1 << 20

type accountKey struct{}

type principalKey struct{}

// WithAccount stores the account of the authenticated caller in ctx (and
// its name, see PrincipalFrom). It is the SigV4 middleware's WithCredential
// hook, and is also used by the intakes.
func WithAccount(ctx context.Context, cred *credentials.Credential) context.Context {
	if cred == nil || cred.AccountID == "" {
		return ctx
	}
	if name := principalName(cred); name != "" {
		ctx = context.WithValue(ctx, principalKey{}, name)
	}
	return context.WithValue(ctx, accountKey{}, cred.AccountID)
}

func principalName(cred *credentials.Credential) string {
	if cred.Label != "" {
		return cred.Label
	}
	return cred.AccessKeyID
}

// PrincipalFrom returns the name of the authenticated caller stored by
// WithAccount ("" when unauthenticated). Dashboards record it as their
// creator.
func PrincipalFrom(ctx context.Context) string {
	s, _ := ctx.Value(principalKey{}).(string)
	return s
}

// AccountFrom returns the account stored by WithAccount, or fallback.
func AccountFrom(ctx context.Context, fallback string) string {
	if a, ok := ctx.Value(accountKey{}).(string); ok && a != "" {
		return a
	}
	return fallback
}

// Handler serves the CloudWatch API.
type Handler struct {
	engine         *cloudwatch.Engine
	defaultAccount string
	log            logger.LoggerInterface
}

// NewHandler creates the CloudWatch API handler. defaultAccount is used
// when the request is not authenticated (auth disabled).
func NewHandler(engine *cloudwatch.Engine, defaultAccount string, log logger.LoggerInterface) *Handler {
	return &Handler{engine: engine, defaultAccount: defaultAccount, log: log}
}

func (h *Handler) account(ctx context.Context) string { return AccountFrom(ctx, h.defaultAccount) }

type actionFunc func(h *Handler, ctx context.Context, req *protocol.Request) (any, *protocol.Error)

var actions = map[string]actionFunc{
	"PutMetricData":       (*Handler).putMetricData,
	"ListMetrics":         (*Handler).listMetrics,
	"GetMetricData":       (*Handler).getMetricData,
	"GetMetricStatistics": (*Handler).getMetricStatistics,

	"PutMetricAlarm":          (*Handler).putMetricAlarm,
	"DescribeAlarms":          (*Handler).describeAlarms,
	"DescribeAlarmsForMetric": (*Handler).describeAlarmsForMetric,
	"DeleteAlarms":            (*Handler).deleteAlarms,
	"SetAlarmState":           (*Handler).setAlarmState,
	"EnableAlarmActions":      (*Handler).enableAlarmActions,
	"DisableAlarmActions":     (*Handler).disableAlarmActions,
	"DescribeAlarmHistory":    (*Handler).describeAlarmHistory,
	"TagResource":             (*Handler).tagResource,
	"UntagResource":           (*Handler).untagResource,
	"ListTagsForResource":     (*Handler).listTagsForResource,

	"PutDashboard":     (*Handler).putDashboard,
	"GetDashboard":     (*Handler).getDashboard,
	"ListDashboards":   (*Handler).listDashboards,
	"DeleteDashboards": (*Handler).deleteDashboards,
}

// Actions returns the names of the implemented actions.
func Actions() []string {
	out := make([]string, 0, len(actions))
	for a := range actions {
		out = append(out, a)
	}
	return out
}

// ServeHTTP implements http.Handler for CloudWatch API requests.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	requestID := id.NewUUID()
	kind, action, ok := protocol.Detect(r)
	if !ok {
		protocol.WriteError(w, protocol.Query, requestID, protocol.InvalidAction(""))
		return
	}
	if r.Method != http.MethodPost && !(kind == protocol.Query && r.Method == http.MethodGet) {
		protocol.WriteError(w, kind, requestID, &protocol.Error{Code: "InvalidAction", Message: "Use POST.", Status: http.StatusMethodNotAllowed, Sender: true})
		return
	}
	req, err := protocol.ReadRequest(r, kind, action, MaxRequestBodySize)
	if err != nil {
		var pe *protocol.Error
		if !errors.As(err, &pe) {
			pe = protocol.InternalError("failed to read request body")
		}
		protocol.WriteError(w, kind, requestID, pe)
		return
	}
	fn, ok := actions[req.Action]
	if !ok {
		cwmetrics.APIRequests.WithLabelValues("unknown", kind.String(), "unknown").Inc()
		protocol.WriteError(w, kind, requestID, protocol.InvalidAction(req.Action))
		return
	}
	out, apiErr := fn(h, r.Context(), req)
	if apiErr != nil {
		cwmetrics.APIRequests.WithLabelValues(req.Action, kind.String(), "error").Inc()
		if apiErr.Status >= 500 {
			h.log.Errorf("%s failed: %s", req.Action, apiErr.Message)
		}
		protocol.WriteError(w, kind, requestID, apiErr)
		return
	}
	cwmetrics.APIRequests.WithLabelValues(req.Action, kind.String(), "success").Inc()
	protocol.WriteResponse(w, kind, req.Action, requestID, out)
}

func decode(req *protocol.Request, out any) *protocol.Error {
	if err := req.Decode(out); err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) {
			return pe
		}
		return protocol.InvalidParameterValue("%s", err.Error())
	}
	return nil
}

func engineError(err error) *protocol.Error {
	var ve *cloudwatch.ValidationError
	if errors.As(err, &ve) {
		return protocol.InvalidParameterValue("%s", ve.Msg)
	}
	return protocol.InternalError(err.Error())
}
