package main

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
)

// awsServiceIDs maps an openaws service to the AWS SDK service identifiers it
// answers, as used in the `[services]` section of ~/.aws/config and in the
// AWS_ENDPOINT_URL_<ID> variables. OpenIAM serves both IAM and STS, OpenFlags
// both AppConfig and AppConfigData.
var awsServiceIDs = map[string][]string{
	"s3":         {"s3"},
	"sqs":        {"sqs"},
	"ssm":        {"ssm"},
	"iam":        {"iam", "sts"},
	"ecr":        {"ecr"},
	"codedeploy": {"codedeploy"},
	"cloudwatch": {"cloudwatch"},
	"flags":      {"appconfig", "appconfigdata"},
}

// profileNameRe restricts the profile name to what is safe in the generated
// INI and shell snippets.
var profileNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// accessKeyIDRe matches an access key ID typed into the form.
var accessKeyIDRe = regexp.MustCompile(`^[A-Z0-9]{16,128}$`)

// cliEndpoint is one AWS SDK service identifier pointed at an openaws service.
type cliEndpoint struct {
	ServiceID string
	EnvVar    string
	URL       string
	Service   string
}

// cliSetup is the CLI setup page: the form values and the generated snippets.
type cliSetup struct {
	Profile     string
	Region      string
	AccessKeyID string
	// SecretPlaceholder stands for the secret, which the console never sees.
	SecretPlaceholder string
	Endpoints         []cliEndpoint
	// Skipped are registered services without an AWS SDK counterpart.
	Skipped []string
	// IAMManaged is set when OpenIAM authenticates the services.
	IAMManaged     bool
	ConfigFile     string
	ConfigCommands string
	EnvVars        string
}

const secretPlaceholder = "<secret-access-key>"

// handleCLISetup renders the AWS CLI / SDK setup for the registered services.
// The form is a GET without the secret: it only fills the profile name,
// region and access key ID into the snippets.
func (a *app) handleCLISetup(w http.ResponseWriter, r *http.Request) {
	d := a.newPage(r, "CLI setup", "cli")
	d.HideRefreshControl = true // generated from the settings, nothing live
	st := a.state.snapshot().Settings
	q := r.URL.Query()
	profile := strings.TrimSpace(q.Get("profile"))
	if profile == "" {
		profile = "openaws"
	}
	if !profileNameRe.MatchString(profile) {
		d.Error = "Profile names may only contain letters, digits, '.', '_' and '-'."
		profile = "openaws"
	}
	region := strings.TrimSpace(q.Get("region"))
	if region == "" || !profileNameRe.MatchString(region) {
		region = firstNonEmpty(st.Region, "us-east-1")
	}
	accessKeyID := strings.TrimSpace(q.Get("accessKeyId"))
	if accessKeyID != "" && !accessKeyIDRe.MatchString(accessKeyID) {
		d.Error = "That does not look like an access key ID (upper-case letters and digits)."
		accessKeyID = ""
	}
	d.CLI = buildCLISetup(d.Services, profile, region, accessKeyID)
	a.render(w, "cli_setup.html", d)
}

// buildCLISetup generates the ~/.aws/config profile, the equivalent
// `aws configure set` commands and the environment variables for services.
func buildCLISetup(services []serviceView, profile, region, accessKeyID string) *cliSetup {
	c := &cliSetup{Profile: profile, Region: region, AccessKeyID: accessKeyID, SecretPlaceholder: secretPlaceholder}
	for _, s := range services {
		ids, ok := awsServiceIDs[s.Name]
		if !ok || s.Endpoint == "" {
			c.Skipped = append(c.Skipped, s.Title)
			continue
		}
		if s.IAMManaged {
			c.IAMManaged = true
		}
		for _, id := range ids {
			c.Endpoints = append(c.Endpoints, cliEndpoint{
				ServiceID: id, EnvVar: "AWS_ENDPOINT_URL_" + strings.ToUpper(id), URL: s.Endpoint, Service: s.Title,
			})
		}
	}
	sort.Slice(c.Endpoints, func(i, j int) bool { return c.Endpoints[i].ServiceID < c.Endpoints[j].ServiceID })

	keyID := accessKeyID
	if keyID == "" {
		keyID = "<access-key-id>"
	}
	servicesSection := profile + "-services"

	var cfg strings.Builder
	fmt.Fprintf(&cfg, "# ~/.aws/config\n[profile %s]\nregion = %s\nservices = %s\n\n[services %s]\n", profile, region, servicesSection, servicesSection)
	for _, e := range c.Endpoints {
		fmt.Fprintf(&cfg, "%s =\n  endpoint_url = %s\n", e.ServiceID, e.URL)
	}
	fmt.Fprintf(&cfg, "\n# ~/.aws/credentials\n[%s]\naws_access_key_id = %s\naws_secret_access_key = %s\n", profile, keyID, secretPlaceholder)
	c.ConfigFile = cfg.String()

	var cmds strings.Builder
	fmt.Fprintf(&cmds, "aws configure set aws_access_key_id %s --profile %s\n", keyID, profile)
	fmt.Fprintf(&cmds, "aws configure set aws_secret_access_key '%s' --profile %s\n", secretPlaceholder, profile)
	fmt.Fprintf(&cmds, "aws configure set region %s --profile %s\n", region, profile)
	fmt.Fprintf(&cmds, "aws configure set services %s --profile %s\n", servicesSection, profile)
	// `aws configure set` cannot write a [services] section: append it.
	fmt.Fprintf(&cmds, "cat >> ~/.aws/config <<'EOF'\n\n[services %s]\n", servicesSection)
	for _, e := range c.Endpoints {
		fmt.Fprintf(&cmds, "%s =\n  endpoint_url = %s\n", e.ServiceID, e.URL)
	}
	fmt.Fprintf(&cmds, "EOF\nexport AWS_PROFILE=%s\naws sts get-caller-identity", profile)
	c.ConfigCommands = cmds.String()

	var env strings.Builder
	fmt.Fprintf(&env, "export AWS_ACCESS_KEY_ID=%s\nexport AWS_SECRET_ACCESS_KEY='%s'\nexport AWS_REGION=%s\n", keyID, secretPlaceholder, region)
	for _, e := range c.Endpoints {
		fmt.Fprintf(&env, "export %s=%s\n", e.EnvVar, e.URL)
	}
	c.EnvVars = strings.TrimSuffix(env.String(), "\n")
	return c
}
