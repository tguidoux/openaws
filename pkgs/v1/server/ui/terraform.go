package ui

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// TerraformOptions configures the shared Terraform page of a service UI.
type TerraformOptions struct {
	// Service is the service name (e.g. "sqs"), used to link its docs and
	// example in the repository.
	Service string
	// EndpointURL is the service API URL clients use (e.g. http://localhost:9324).
	EndpointURL string
	// Region is the service region.
	Region string
	// Example is the runnable examples/<svc>/terraform/main.tf, embedded by
	// the examples/<svc>/terraform Go package so the page cannot drift from
	// it. Empty when the service has no hashicorp/aws resources.
	Example string
	// Unsupported explains why the service has no Terraform resources (shown
	// when Example is empty).
	Unsupported string
	// Notes are service-specific caveats shown under the provider block.
	Notes []string
}

// TerraformResource is one resource or data source used by the example.
type TerraformResource struct {
	Type       string
	DataSource bool
}

// TerraformView is the content of the Terraform page.
type TerraformView struct {
	Service     string
	EndpointURL string
	Region      string
	// Provider is a ready-to-use terraform/variable/provider setup: the
	// example's provider block with the region and endpoints pointing at
	// this server.
	Provider string
	// Endpoints are the provider endpoint keys that point at this service.
	Endpoints []string
	// Resources are the resources and data sources the example manages.
	Resources []TerraformResource
	// Example is the example without its terraform, variable and provider
	// blocks (resources, data sources and outputs).
	Example string
	// Run lists the commands to apply the configuration.
	Run         string
	Unsupported string
	Notes       []string
	DocsURL     string
	ExampleURL  string
}

// HasExample reports whether the service has Terraform resources.
func (v TerraformView) HasExample() bool { return v.Provider != "" }

// TerraformPage is the data for the shared Terraform template.
type TerraformPage struct {
	*Page
	Terraform TerraformView
}

// TerraformTemplate returns the shared Terraform page template source. The
// page expects data of type *ui.TerraformPage (or any value exposing
// .Terraform and the shared page fields).
func TerraformTemplate() string {
	return mustRead(assetsFS, "templates/terraform.html")
}

// TerraformRoutes registers the shared Terraform page on mux:
//
//	GET /terraform — hashicorp/aws provider setup and examples for this service
//
// render is provided by the service (usually its credentials/metrics render).
func TerraformRoutes(mux *http.ServeMux, opts TerraformOptions, render func(http.ResponseWriter, *TerraformPage)) {
	view := NewTerraformView(opts)
	mux.HandleFunc("GET /terraform", func(w http.ResponseWriter, r *http.Request) {
		render(w, &TerraformPage{Page: &Page{Title: "Terraform", Nav: "terraform", HideRefreshControl: true}, Terraform: view})
	})
}

const repoURL = "https://github.com/tguidoux/openaws/blob/main/"

// NewTerraformView builds the Terraform page content from a service example.
func NewTerraformView(opts TerraformOptions) TerraformView {
	endpoint := strings.TrimSuffix(opts.EndpointURL, "/")
	v := TerraformView{
		Service:     opts.Service,
		EndpointURL: endpoint,
		Region:      opts.Region,
		Unsupported: opts.Unsupported,
		Notes:       opts.Notes,
		DocsURL:     repoURL + "docs/terraform.md",
	}
	if opts.Service != "" {
		v.DocsURL = repoURL + "docs/" + opts.Service + "/README.md"
	}
	lines := strings.Split(strings.ReplaceAll(opts.Example, "\r\n", "\n"), "\n")
	tfStart, tfEnd := findBlock(lines, `terraform {`)
	provStart, provEnd := findBlock(lines, `provider "aws" {`)
	if provStart < 0 {
		return v
	}
	v.ExampleURL = repoURL + "examples/" + opts.Service + "/terraform/main.tf"
	if opts.Service != "" {
		v.DocsURL += "#terraform"
	}

	provider, endpoints := rewriteProvider(lines[provStart:provEnd+1], endpoint, opts.Region)
	var setup strings.Builder
	if tfStart >= 0 {
		setup.WriteString(strings.Join(lines[tfStart:tfEnd+1], "\n"))
		setup.WriteString("\n\n")
	}
	setup.WriteString(terraformVariables)
	setup.WriteString(strings.Join(provider, "\n"))
	setup.WriteString("\n")
	v.Provider = setup.String()
	v.Endpoints = endpoints

	rest := lines[provEnd+1:]
	v.Example = strings.TrimSpace(strings.Join(rest, "\n")) + "\n"
	v.Resources = terraformResources(v.Example)
	v.Run = terraformRun
	return v
}

const terraformRun = `# Access keys from the Credentials page
export TF_VAR_access_key="AKIA..."
export TF_VAR_secret_key="..."
terraform init
terraform apply
`

// terraformVariables declares the credentials read by the provider block
// (set them with TF_VAR_access_key / TF_VAR_secret_key).
const terraformVariables = `variable "access_key" {
  description = "openaws access key ID (Credentials page)"
  type        = string
}

variable "secret_key" {
  description = "openaws secret access key"
  type        = string
  sensitive   = true
}

`

// findBlock returns the first and last line of the top-level block opened by
// a line equal to header (closed by a "}" at column 0), or -1, -1.
func findBlock(lines []string, header string) (int, int) {
	for i, l := range lines {
		if strings.TrimRight(l, " \t") != header {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			if strings.TrimRight(lines[j], " \t") == "}" {
				return i, j
			}
		}
		return -1, -1
	}
	return -1, -1
}

var (
	assignment  = regexp.MustCompile(`^(\s*)([a-z0-9_]+)(\s*=\s*)"[^"]*"(.*)$`)
	resourceDef = regexp.MustCompile(`(?m)^(resource|data) "([a-z0-9_]+)"`)
)

// rewriteProvider points the region and every endpoint of a provider block at
// this server. Comments inside the endpoints block are dropped: they describe
// the example's local address.
func rewriteProvider(block []string, endpoint, region string) ([]string, []string) {
	out := make([]string, 0, len(block))
	var endpoints []string
	inEndpoints := false
	for _, l := range block {
		trimmed := strings.TrimSpace(l)
		switch {
		case trimmed == "endpoints {":
			inEndpoints = true
		case inEndpoints && trimmed == "}":
			inEndpoints = false
		case inEndpoints && strings.HasPrefix(trimmed, "#"):
			continue
		case inEndpoints:
			if m := assignment.FindStringSubmatch(l); m != nil {
				endpoints = append(endpoints, m[2])
				l = m[1] + m[2] + m[3] + fmt.Sprintf("%q", endpoint) + m[4]
			}
		default:
			if m := assignment.FindStringSubmatch(l); m != nil && m[2] == "region" && region != "" {
				l = m[1] + m[2] + m[3] + fmt.Sprintf("%q", region) + m[4]
			}
		}
		out = append(out, l)
	}
	return out, endpoints
}

// terraformResources lists the distinct resources and data sources of a
// configuration, in order of appearance.
func terraformResources(src string) []TerraformResource {
	seen := map[string]bool{}
	var out []TerraformResource
	for _, m := range resourceDef.FindAllStringSubmatch(src, -1) {
		key := m[1] + "." + m[2]
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, TerraformResource{Type: m[2], DataSource: m[1] == "data"})
	}
	return out
}
