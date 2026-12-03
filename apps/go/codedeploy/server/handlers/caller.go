package handlers

import (
	"context"
	"net/http"
	"strconv"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
)

// AutoApproveHeader asks CreateDeployment to auto-approve the deployment,
// like the "autoApprove" member, for AWS SDK clients that cannot send
// members unknown to the CodeDeploy model (openaws extension).
const AutoApproveHeader = "X-Openaws-Auto-Approve"

type callerKey struct{}

type autoApproveKey struct{}

// WithCaller stores the authenticated caller name (access key of the local
// credential store) in ctx; the SigV4 middleware's WithCredential hook sets it.
func WithCaller(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, callerKey{}, name)
}

// Caller returns the principal of an API request: the IAM ARN with OpenIAM,
// else the access key set by WithCaller, else "" (auth disabled).
func Caller(ctx context.Context) string {
	if id := iampolicy.IdentityFromContext(ctx); id != nil && id.ARN != "" {
		return id.ARN
	}
	name, _ := ctx.Value(callerKey{}).(string)
	return name
}

// AutoApproveRequested reports whether a request carries AutoApproveHeader
// set to a true value.
func AutoApproveRequested(r *http.Request) bool {
	v, err := strconv.ParseBool(r.Header.Get(AutoApproveHeader))
	return err == nil && v
}

// WithAutoApprove records AutoApproveRequested in ctx for the action handlers.
func WithAutoApprove(ctx context.Context, r *http.Request) context.Context {
	if !AutoApproveRequested(r) {
		return ctx
	}
	return context.WithValue(ctx, autoApproveKey{}, true)
}

func autoApproveFromContext(ctx context.Context) bool {
	v, _ := ctx.Value(autoApproveKey{}).(bool)
	return v
}
