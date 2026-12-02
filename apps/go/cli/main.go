// Command openaws manages openaws services without any web UI.
//
//	openaws credentials list   --endpoint http://localhost:9324
//	openaws credentials create --endpoint http://localhost:9324 [--label ci] [--access-key-id AKIA... --secret-access-key ...]
//	openaws credentials delete --endpoint http://localhost:9324 <id>
//	openaws info               --endpoint http://localhost:9324
//	openaws services           --console http://localhost:9320
//	openaws onboard            --console http://localhost:9320 [--password ...] [--create-key] [--display-name ...]
//	openaws iam put-oidc-jwks  --endpoint http://localhost:9380 --provider-arn ARN --jwks-file jwks.json
//
// The admin/openaws token is read from --token or $OPENAWS_TOKEN.
// --endpoint may be repeated to create the same access key on several
// services at once (the key is generated once and imported everywhere).
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
)

const usage = `openaws manages openaws services without a web UI.

Usage:
  openaws credentials list   --endpoint URL
  openaws credentials create --endpoint URL [--endpoint URL...] [--label L] [--region R] [--account-id A]
                             [--access-key-id ID --secret-access-key SECRET] [--json]
  openaws credentials delete --endpoint URL ID
  openaws info               --endpoint URL
  openaws services           --console URL
  openaws onboard            --console URL [--password P] [--create-key] [--key-label L]
                             [--display-name N] [--region R] [--account-id A] [--json]
  openaws iam put-oidc-jwks  --endpoint URL --provider-arn ARN --jwks-file FILE|-

The token is read from --token or the OPENAWS_TOKEN environment variable. It is
the "openaws.token" value configured on the services and the console.

"iam put-oidc-jwks" uploads the signing keys of an OpenIAM OpenID Connect
provider (e.g. kubectl get --raw /openid/v1/jwks | openaws iam put-oidc-jwks
--provider-arn ... --jwks-file -) for issuers OpenIAM cannot reach. An empty
file removes the uploaded keys. It signs the request with the standard AWS
credentials (environment, profile, web identity, ...); --endpoint defaults to
AWS_ENDPOINT_URL_IAM or AWS_ENDPOINT_URL.
`

// multiFlag collects repeated string flags.
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer, getenv func(string) string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(out, usage)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	switch args[0] {
	case "credentials":
		if len(args) < 2 {
			return errors.New("credentials needs a subcommand: list, create or delete")
		}
		return runCredentials(ctx, args[1], args[2:], out, getenv)
	case "info":
		fs, c := newFlags("info", getenv)
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		client, err := c.single()
		if err != nil {
			return err
		}
		info, err := client.Info(ctx)
		if err != nil {
			return err
		}
		return printJSON(out, info)
	case "services":
		fs, c := newFlags("services", getenv)
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return consoleCall(ctx, c, http.MethodGet, "/api/v1/services", nil, out, false)
	case "onboard":
		return runOnboard(ctx, args[1:], out, getenv)
	case "iam":
		if len(args) < 2 || args[1] != "put-oidc-jwks" {
			return errors.New("iam needs a subcommand: put-oidc-jwks")
		}
		return runPutOIDCJWKS(ctx, args[2:], out, os.Stdin, getenv)
	default:
		return fmt.Errorf("unknown command %q (run 'openaws help')", args[0])
	}
}

// common holds the connection flags.
type common struct {
	endpoints multiFlag
	console   string
	token     string
	asJSON    bool
}

func newFlags(name string, getenv func(string) string) (*flag.FlagSet, *common) {
	c := &common{}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.Var(&c.endpoints, "endpoint", "service API endpoint (repeatable)")
	fs.StringVar(&c.console, "console", getenv("OPENAWS_CONSOLE"), "console URL ($OPENAWS_CONSOLE)")
	fs.StringVar(&c.token, "token", getenv("OPENAWS_TOKEN"), "openaws admin token ($OPENAWS_TOKEN)")
	fs.BoolVar(&c.asJSON, "json", false, "print JSON")
	return fs, c
}

func (c *common) clients() ([]*admin.Client, error) {
	if len(c.endpoints) == 0 {
		return nil, errors.New("--endpoint is required")
	}
	if c.token == "" {
		return nil, errors.New("a token is required (--token or OPENAWS_TOKEN)")
	}
	out := make([]*admin.Client, 0, len(c.endpoints))
	for _, e := range c.endpoints {
		out = append(out, admin.NewClient(e, c.token))
	}
	return out, nil
}

func (c *common) single() (*admin.Client, error) {
	clients, err := c.clients()
	if err != nil {
		return nil, err
	}
	if len(clients) != 1 {
		return nil, errors.New("exactly one --endpoint is required")
	}
	return clients[0], nil
}

func runCredentials(ctx context.Context, sub string, args []string, out io.Writer, getenv func(string) string) error {
	fs, c := newFlags("credentials "+sub, getenv)
	var label, region, accountID, keyID, secret string
	if sub == "create" {
		fs.StringVar(&label, "label", "cli", "credential label")
		fs.StringVar(&region, "region", "", "region (default: service region)")
		fs.StringVar(&accountID, "account-id", "", "account ID (default: service account)")
		fs.StringVar(&keyID, "access-key-id", "", "import this access key ID instead of generating one")
		fs.StringVar(&secret, "secret-access-key", "", "secret for --access-key-id")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}

	switch sub {
	case "list":
		client, err := c.single()
		if err != nil {
			return err
		}
		creds, err := client.ListCredentials(ctx)
		if err != nil {
			return err
		}
		if c.asJSON {
			return printJSON(out, creds)
		}
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tLABEL\tACCESS KEY ID\tREGION\tACCOUNT\tCREATED")
		for _, cr := range creds {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", cr.ID, cr.Label, cr.AccessKeyID, cr.Region, cr.AccountID, cr.CreatedAt.Format(time.RFC3339))
		}
		return tw.Flush()

	case "create":
		clients, err := c.clients()
		if err != nil {
			return err
		}
		if (keyID == "") != (secret == "") {
			return errors.New("--access-key-id and --secret-access-key must be used together")
		}
		// With several endpoints, generate the key once so it works everywhere.
		if keyID == "" && len(clients) > 1 {
			keyID, secret, err = generateKey()
			if err != nil {
				return err
			}
		}
		req := admin.CreateRequest{Label: label, AccessKeyID: keyID, SecretAccessKey: secret, Region: region, AccountID: accountID}
		var created *admin.Credential
		for i, client := range clients {
			cred, err := client.CreateCredential(ctx, req)
			if err != nil {
				return fmt.Errorf("%s: %w", c.endpoints[i], err)
			}
			created = cred
		}
		if c.asJSON {
			return printJSON(out, created)
		}
		fmt.Fprintf(out, "Created access key on %d service(s). The secret is shown only once:\n\n", len(clients))
		fmt.Fprintf(out, "export AWS_ACCESS_KEY_ID=%s\nexport AWS_SECRET_ACCESS_KEY=%s\nexport AWS_DEFAULT_REGION=%s\n",
			created.AccessKeyID, created.SecretAccessKey, created.Region)
		return nil

	case "delete":
		client, err := c.single()
		if err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: openaws credentials delete --endpoint URL ID")
		}
		if err := client.DeleteCredential(ctx, fs.Arg(0)); err != nil {
			return err
		}
		fmt.Fprintf(out, "Deleted credential %s\n", fs.Arg(0))
		return nil
	default:
		return fmt.Errorf("unknown credentials subcommand %q (list, create, delete)", sub)
	}
}

func runOnboard(ctx context.Context, args []string, out io.Writer, getenv func(string) string) error {
	fs, c := newFlags("onboard", getenv)
	var req struct {
		Password    string `json:"password"`
		DisplayName string `json:"displayName,omitempty"`
		Region      string `json:"region,omitempty"`
		AccountID   string `json:"accountId,omitempty"`
		CreateKey   bool   `json:"createKey"`
		KeyLabel    string `json:"keyLabel,omitempty"`
	}
	fs.StringVar(&req.Password, "password", getenv("OPENAWS_CONSOLE_PASSWORD"), "console password ($OPENAWS_CONSOLE_PASSWORD)")
	fs.StringVar(&req.DisplayName, "display-name", "", "console display name")
	fs.StringVar(&req.Region, "region", "", "default region")
	fs.StringVar(&req.AccountID, "account-id", "", "default account ID")
	fs.BoolVar(&req.CreateKey, "create-key", true, "create the first access key on every registered service")
	fs.StringVar(&req.KeyLabel, "key-label", "onboarding", "label of the first access key")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return consoleCall(ctx, c, http.MethodPost, "/api/v1/onboarding", req, out, true)
}

// consoleCall calls a console machine endpoint and prints the JSON response.
func consoleCall(ctx context.Context, c *common, method, path string, body any, out io.Writer, onboarding bool) error {
	if c.console == "" {
		return errors.New("--console is required (or OPENAWS_CONSOLE)")
	}
	if c.token == "" {
		return errors.New("a token is required (--token or OPENAWS_TOKEN)")
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.console, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("console returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if onboarding && !c.asJSON {
		var res struct {
			Credential *admin.Credential `json:"credential"`
			Services   []struct {
				Service string `json:"service"`
				OK      bool   `json:"ok"`
				Message string `json:"message"`
			} `json:"services"`
		}
		if err := json.Unmarshal(data, &res); err != nil {
			return err
		}
		fmt.Fprintln(out, "Console onboarded.")
		for _, s := range res.Services {
			mark := "ok"
			if !s.OK {
				mark = "FAILED"
			}
			fmt.Fprintf(out, "  %-10s %s: %s\n", s.Service, mark, s.Message)
		}
		if res.Credential != nil {
			fmt.Fprintf(out, "\nFirst access key (shown only once):\n\nexport AWS_ACCESS_KEY_ID=%s\nexport AWS_SECRET_ACCESS_KEY=%s\nexport AWS_DEFAULT_REGION=%s\n",
				res.Credential.AccessKeyID, res.Credential.SecretAccessKey, res.Credential.Region)
		}
		return nil
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, data, "", "  ") == nil {
		data = pretty.Bytes()
	}
	_, err = fmt.Fprintln(out, string(data))
	return err
}

// generateKey creates an AWS-style key pair (same format as the services).
func generateKey() (string, string, error) {
	const charset = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return "", "", err
	}
	for i := range id {
		id[i] = charset[int(id[i])%len(charset)]
	}
	secret := make([]byte, 20)
	if _, err := rand.Read(secret); err != nil {
		return "", "", err
	}
	return "AKIA" + string(id), hex.EncodeToString(secret), nil
}

func printJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
