package main

import (
	"github.com/tguidoux/openaws/apps/go/iam/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// newAuthMiddleware wires the shared SigV4 middleware (pkgs/v1/server/middleware)
// for the IAM and STS APIs: IAM Query protocol errors, the "iam" and "sts"
// credential scopes, and access keys resolved by the engine itself (root keys
// from the credential store, IAM user keys and STS temporary credentials).
// The handlers then authorize each action against the caller's policies.
// IAM is a global service: the credential scope region is not checked.
func newAuthMiddleware(engine *iam.Engine, log logger.LoggerInterface) middleware.Middleware {
	return middleware.Auth(middleware.AuthOptions{
		Service:              "iam",
		AdditionalServices:   []string{"sts"},
		IAM:                  iamauth.Local{Resolver: engine},
		WriteError:           handlers.WriteAuthError,
		AllowLegacyQueryAuth: false,
		StrictSigV4Checks:    true,
		Log:                  log,
	})
}
