package main

import (
	"github.com/tguidoux/openaws/apps/go/iam/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

// newAuthMiddleware wires the shared SigV4 middleware (pkgs/v1/server/middleware)
// for the IAM and STS APIs: IAM Query protocol errors, the "iam" and "sts"
// credential scopes, and access keys resolved by the engine itself (root keys
// from the credential store, IAM user keys and STS temporary credentials).
// The handlers then authorize each action against the caller's policies.
// IAM is a global service: the credential scope region is not checked.
// AssumeRoleWithWebIdentity is served unsigned, as on AWS: the web identity
// token and the role trust policy authorize it.
func newAuthMiddleware(engine *iam.Engine, log logger.LoggerInterface) middleware.Middleware {
	return middleware.Auth(middleware.AuthOptions{
		Service:              "iam",
		AdditionalServices:   []string{"sts"},
		AnonymousActions:     handlers.AnonymousActions,
		IAM:                  iamauth.Local{Resolver: engine},
		WriteError:           handlers.WriteAuthError,
		AllowLegacyQueryAuth: false,
		StrictSigV4Checks:    true,
		Log:                  log,
	})
}

// uiAuth is the sign-in of the OpenIAM web UI. The UI manages every user,
// policy and root access key, so it accepts root access keys and principals
// allowed "iam:*" on every resource (AdministratorAccess, IAMFullAccess);
// only root principals can manage root access keys. The openaws console
// signs in with the shared token. With auth disabled the UI is open, like
// the API.
func uiAuth(cfg ServerConfig, engine *iam.Engine, log logger.LoggerInterface) ui.Auth {
	return ui.Auth{
		Service:      "iam",
		Title:        "OpenIAM",
		Open:         !cfg.Auth.IsEnabled(),
		Authenticate: iamauth.UIAuthenticator(iamauth.Local{Resolver: engine}, cfg.Iam.AccountID, "iam"),
		Tokens:       cfg.OpenAWS.UITokens(),
		AllowedHosts: cfg.UI.AllowedHosts,
		Log:          log,
	}
}
