package console

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
)

// Integration is the `openaws` config section shared by every service. It
// groups the optional management features:
//
//	openaws:
//	  token: "..."              # admin API + console registration token (OPENAWS__TOKEN)
//	  console:
//	    url: "http://console:8080"   # register with the console (OPENAWS__CONSOLE__URL)
//	    apiUrl: "http://sqs:9324"    # how the console reaches this service
//	    uiUrl:  "http://sqs:9325"
//	    publicUrl: "https://sqs.example.com"  # endpoint shown to users
//	  iam:
//	    url: "http://iam:9380"   # enforce OpenIAM on this service (OPENAWS__IAM__URL)
//
// With no token, the admin API is off and the service does not register.
// With iam.url (and the token), every request is authenticated and authorized
// by OpenIAM (see pkgs/v1/server/iamauth).
type Integration struct {
	// Token enables the admin API (/openaws/admin/v1/) and authenticates
	// console registration. Use the same value on the console and every service.
	Token string `yaml:"token"`
	// Console configures registration with the openaws console.
	Console Config `yaml:"console"`
	// IAM enforces OpenIAM users, roles and policies on the service.
	IAM iamauth.Config `yaml:"iam"`
}

// UITokens are the tokens the openaws console may use to sign in to the
// service web UI: openaws.token and, when set, openaws.console.token (the
// registration token the console shares).
func (i Integration) UITokens() []string {
	var out []string
	for _, t := range []string{i.Token, i.Console.Token} {
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

// Service is what a service passes to Setup.
type Service struct {
	Name        string
	Title       string
	Description string
	Region      string
	AccountID   string
	AuthEnabled bool
	// DefaultAPIURL is used when openaws.console.apiUrl is empty, typically
	// "http://<nodeAddress>".
	DefaultAPIURL string
	// DefaultUIURL is used when openaws.console.uiUrl is empty (empty when the
	// UI is disabled).
	DefaultUIURL string
	// Credentials is the service credential store (nil when none).
	Credentials credentials.CredentialStore
	// Overview computes the at-a-glance state the console home shows for
	// this service (GET /openaws/admin/v1/overview). Nil: no summary.
	Overview admin.OverviewFunc
}

// Setup wires the admin API in front of apiHandler and starts console
// registration. It returns the wrapped API handler and a stop function.
func Setup(cfg Integration, svc Service, apiHandler http.Handler, log logger.LoggerInterface) (http.Handler, func()) {
	adminCfg := admin.Config{Token: cfg.Token}
	h := admin.New(adminCfg, admin.Info{
		Service: svc.Name, Title: svc.Title, Region: svc.Region,
		AccountID: svc.AccountID, AuthEnabled: svc.AuthEnabled,
	}, svc.Credentials, log).WithOverview(svc.Overview)
	if adminCfg.Enabled() {
		log.Infof("admin API enabled on %s", admin.PathPrefix)
	}

	consoleCfg := cfg.Console
	if consoleCfg.Token == "" {
		consoleCfg.Token = cfg.Token
	}
	apiURL := firstNonEmpty(consoleCfg.APIURL, svc.DefaultAPIURL)
	uiURL := firstNonEmpty(consoleCfg.UIURL, svc.DefaultUIURL)
	stop := Start(consoleCfg, Registration{
		Name: svc.Name, Title: svc.Title, Description: svc.Description,
		APIURL: apiURL, UIURL: uiURL,
		PublicURL: firstNonEmpty(consoleCfg.PublicURL, svc.DefaultAPIURL),
		Region:    svc.Region, AccountID: svc.AccountID,
		AdminAPI:   adminCfg.Enabled(),
		IAMManaged: cfg.IAM.Enabled() && svc.Name != "iam",
	}, log)
	return h.Wrap(apiHandler), stop
}

// HTTPURL builds "http(s)://<address>" from a host:port address (or returns
// address unchanged when it is already a URL).
func HTTPURL(address string, tls bool) string {
	if address == "" || strings.HasPrefix(address, "http://") || strings.HasPrefix(address, "https://") {
		return address
	}
	scheme := "http"
	if tls {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s", scheme, address)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
