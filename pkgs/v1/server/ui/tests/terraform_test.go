package tests

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

const exampleTF = `terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

variable "access_key" {
  type    = string
  default = "AKIAIOSFODNN7EXAMPLE"
}

provider "aws" {
  region     = "us-east-1"
  access_key = var.access_key

  skip_credentials_validation = true

  endpoints {
    # Local example address.
    ssm = "http://localhost:9330"
    kms = "http://localhost:9330"
  }
}

resource "aws_ssm_parameter" "a" {
  name = "/a"
}

resource "aws_ssm_parameter" "b" {
  name = "/b"
}

data "aws_ssm_parameter" "a" {
  name = aws_ssm_parameter.a.name
}
`

func TestNewTerraformViewPointsTheProviderAtTheServer(t *testing.T) {
	v := ui.NewTerraformView(ui.TerraformOptions{
		Service: "ssm", EndpointURL: "https://ssm.example.com/", Region: "eu-west-3", Example: exampleTF,
	})
	require.True(t, v.HasExample())
	assert.Equal(t, []string{"ssm", "kms"}, v.Endpoints)
	assert.Contains(t, v.Provider, `ssm = "https://ssm.example.com"`)
	assert.Contains(t, v.Provider, `kms = "https://ssm.example.com"`)
	assert.Contains(t, v.Provider, `region     = "eu-west-3"`)
	assert.Contains(t, v.Provider, `skip_credentials_validation = true`)
	assert.Contains(t, v.Provider, `source = "hashicorp/aws"`, "the terraform block is kept")
	assert.Contains(t, v.Provider, `variable "secret_key"`, "credentials are declared as variables")
	assert.NotContains(t, v.Provider, "localhost", "no example address leaks into the setup")
	assert.NotContains(t, v.Provider, "AKIAIOSFODNN7EXAMPLE", "the example's dev key default is not offered")

	assert.True(t, strings.HasPrefix(v.Example, `resource "aws_ssm_parameter" "a"`), v.Example)
	assert.NotContains(t, v.Example, `provider "aws"`)
	assert.Equal(t, []ui.TerraformResource{
		{Type: "aws_ssm_parameter"},
		{Type: "aws_ssm_parameter", DataSource: true},
	}, v.Resources)
	assert.Contains(t, v.ExampleURL, "examples/ssm/terraform/main.tf")
	assert.Contains(t, v.DocsURL, "docs/ssm/README.md#terraform")
}

func TestNewTerraformViewWithoutExampleIsUnsupported(t *testing.T) {
	v := ui.NewTerraformView(ui.TerraformOptions{Service: "tickets", EndpointURL: "http://localhost:9350", Unsupported: "no AWS counterpart"})
	assert.False(t, v.HasExample())
	assert.Equal(t, "no AWS counterpart", v.Unsupported)
	assert.NotContains(t, v.DocsURL, "#terraform")
}

func renderTerraform(t *testing.T, opts ui.TerraformOptions) string {
	t.Helper()
	tmpl := ui.ParsePages(map[string]string{"terraform.html": ui.TerraformTemplate()}, template.FuncMap{})["terraform.html"]
	mux := http.NewServeMux()
	ui.TerraformRoutes(mux, opts, func(w http.ResponseWriter, tp *ui.TerraformPage) {
		tp.Base = ui.Base{ServiceName: "OpenSSM"}
		require.NoError(t, tmpl.ExecuteTemplate(w, "layout", tp))
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/terraform", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

func TestTerraformPageRendersProviderExampleAndCopyButtons(t *testing.T) {
	body := renderTerraform(t, ui.TerraformOptions{Service: "ssm", EndpointURL: "http://ssm.internal:9330", Region: "us-east-1", Example: exampleTF})
	assert.Contains(t, body, `<h1>Terraform</h1>`)
	assert.Contains(t, body, `href="/terraform" class="nav-link active"`, "the Terraform tab is active")
	assert.Contains(t, body, `id="terraform-provider"`)
	assert.Contains(t, body, `ssm = &#34;http://ssm.internal:9330&#34;`)
	assert.Contains(t, body, `data-copy="terraform-provider"`)
	assert.Contains(t, body, `data-copy="terraform-example"`)
	assert.Contains(t, body, `aws_ssm_parameter`)
}

func TestTerraformPageExplainsMissingResources(t *testing.T) {
	body := renderTerraform(t, ui.TerraformOptions{Service: "tickets", EndpointURL: "http://localhost:9350", Unsupported: "OpenTickets has no AWS counterpart."})
	assert.Contains(t, body, "No Terraform resources")
	assert.Contains(t, body, "OpenTickets has no AWS counterpart.")
	assert.NotContains(t, body, `id="terraform-provider"`)
}
