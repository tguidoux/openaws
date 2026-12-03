package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/tools/services"
)

const valid = `
services:
  - name: foo
    ports: {api: 1000, ui: 1001, metrics: 1002}
    images:
      - name: foo-server
        target: //apps/go/foo/server:foo_server_image
`

func TestParse_Valid(t *testing.T) {
	r, err := services.Parse([]byte(valid))
	require.NoError(t, err)
	s, err := r.Get("foo")
	require.NoError(t, err)
	assert.Equal(t, "apps/go/foo/server", s.ServerDir())
	assert.Equal(t, "deploy/helm/foo", s.ChartDir())
	assert.Equal(t, "foo-server", s.ServerBinary())
	assert.Equal(t, "foo/", s.TagPrefix())
	assert.Equal(t, []string{"foo"}, r.Names())
	_, err = r.Get("bar")
	assert.ErrorContains(t, err, "unknown service")
}

func TestParse_Invalid(t *testing.T) {
	cases := map[string]string{
		"empty":           `services: []`,
		"bad name":        `services: [{name: Foo, ports: {api: 1, ui: 2, metrics: 3}, images: [{name: Foo-server, target: "//a:b"}]}]`,
		"duplicate":       `services: [{name: foo, ports: {api: 1, ui: 2, metrics: 3}, images: [{name: foo-server, target: "//apps/go/foo/server:foo_server_image"}]}, {name: foo, ports: {api: 4, ui: 5, metrics: 6}, images: [{name: foo-server, target: "//apps/go/foo/server:foo_server_image"}]}]`,
		"port clash":      `services: [{name: foo, ports: {api: 1, ui: 2, metrics: 3}, images: [{name: foo-server, target: "//apps/go/foo/server:foo_server_image"}]}, {name: bar, ports: {api: 1, ui: 5, metrics: 6}, images: [{name: bar-server, target: "//apps/go/bar/server:bar_server_image"}]}]`,
		"no server image": `services: [{name: foo, ports: {api: 1, ui: 2, metrics: 3}, images: [{name: foo-agent, target: "//a:b"}]}]`,
		"wrong target":    `services: [{name: foo, ports: {api: 1, ui: 2, metrics: 3}, images: [{name: foo-server, target: "//x:y"}]}]`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := services.Parse([]byte(content))
			assert.Error(t, err)
		})
	}
}

// TestRepositoryFollowsConventions runs the conformance check against the
// real repository files (provided as Bazel data dependencies).
func TestRepositoryFollowsConventions(t *testing.T) {
	root := repoRoot(t)
	r, err := services.Load(filepath.Join(root, services.RegistryFile))
	require.NoError(t, err)
	assert.Empty(t, services.Check(root, r, services.RegistryFile))
}

func TestCheck_ReportsMissingService(t *testing.T) {
	root := repoRoot(t)
	r, err := services.Parse([]byte(valid))
	require.NoError(t, err)
	problems := services.Check(root, r, services.RegistryFile)
	assert.NotEmpty(t, problems)
	assert.Contains(t, problems[0], "foo:")
}

// TestCheck_ReportsMissingSharedPattern copies a real service into a temporary
// repository and removes pieces every service must have.
func TestCheck_ReportsMissingSharedPattern(t *testing.T) {
	src := repoRoot(t)
	root := t.TempDir()
	copyFile := func(rel string) {
		data, err := os.ReadFile(filepath.Join(src, rel))
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, rel), data, 0o644))
	}
	for _, rel := range []string{
		services.RegistryFile,
		"apps/go/sqs/server/BUILD.bazel", "apps/go/sqs/server/main.go", "apps/go/sqs/server/config.yaml",
		"deploy/helm/sqs/Chart.yaml", "deploy/helm/sqs/values.yaml", "deploy/helm/sqs/templates/all.yaml",
		"deploy/helm/openaws/Chart.yaml", "docs/sqs/README.md", "docs/sqs/configuration.md",
		"apps/docker_compose/openaws/BUILD.bazel",
		"apps/go/sqs/server/ui/server.go",
	} {
		copyFile(rel)
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "apps/docker_compose/openaws/docker-compose.yml"), []byte("services:\n  console: {}\n"), 0o644))
	cfg, err := os.ReadFile(filepath.Join(root, "apps/go/sqs/server/config.yaml"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "apps/go/sqs/server/config.yaml"),
		[]byte(strings.Replace(string(cfg), "rateLimit:", "rateLimitOff:", 1)), 0o644))

	full, err := services.Load(filepath.Join(root, services.RegistryFile))
	require.NoError(t, err)
	sqs, err := full.Get("sqs")
	require.NoError(t, err)
	problems := strings.Join(services.Check(root, &services.Registry{Services: []services.Service{sqs}}, services.RegistryFile), "\n")
	for _, want := range []string{
		"missing deploy/helm/sqs/templates/NOTES.txt",
		"missing docs/sqs/AGENTS.md",
		"missing examples/sqs/README.md",
		"server config.yaml has no rateLimit section",
		"apps/docker_compose/openaws/docker-compose.yml must run the sqs service",
		"missing apps/go/sqs/server/iam_authorizer.go",
		"missing examples/sqs/terraform/main.tf",
		"missing apps/go/sqs/server/llm.txt",
	} {
		assert.Contains(t, problems, want)
	}
}

// TestCheck_ReportsMissingTerraformTab removes the Terraform tab from a copy
// of a service UI.
func TestCheck_ReportsMissingTerraformTab(t *testing.T) {
	src := repoRoot(t)
	root := t.TempDir()
	for _, rel := range []string{services.RegistryFile, "apps/go/sqs/server/ui/server.go", "examples/sqs/terraform/main.tf"} {
		data, err := os.ReadFile(filepath.Join(src, rel))
		require.NoError(t, err)
		if rel == "apps/go/sqs/server/ui/server.go" {
			data = []byte(strings.ReplaceAll(string(data), "sharedui.TerraformRoutes(", "sharedui.NoTerraform("))
		}
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, rel), data, 0o644))
	}
	full, err := services.Load(filepath.Join(root, services.RegistryFile))
	require.NoError(t, err)
	sqs, err := full.Get("sqs")
	require.NoError(t, err)
	problems := strings.Join(services.Check(root, &services.Registry{Services: []services.Service{sqs}}, services.RegistryFile), "\n")
	assert.Contains(t, problems, "apps/go/sqs/server/ui must serve the Terraform tab (sharedui.TerraformRoutes)")
}

func TestActions_FromHeadingsAndActionColumns(t *testing.T) {
	ref := "# API reference\n\n## Queues\n\n#### CreateQueue\n\n| Parameter | Notes |\n|---|---|\n| `QueueUrl` | GetQueueUrl first |\n\n" +
		"| Action | Notes |\n|--------|-------|\n| `PutParameter` / `GetParameter` | uses `DeleteThing` |\n" +
		"| Get/Put/DeleteBucketTagging | `/{bucket}?tagging` |\n\n### Errors\n"
	assert.Equal(t, []string{"CreateQueue", "DeleteBucketTagging", "GetParameter", "PutParameter"}, services.Actions(ref))
	assert.Equal(t, []string{"DeleteBucketTagging", "PutParameter"},
		services.MissingActions(ref, "- CreateQueue: ...\n- GetParameter: Name\n- PutParameterX\n"))
}

// TestCheck_ReportsStaleLLMDoc fails a service whose llm.txt misses an action
// of its api-reference.md or whose main.go does not serve it.
func TestCheck_ReportsStaleLLMDoc(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, rel), []byte(content), 0o644))
	}
	write("apps/go/foo/server/main.go", "package main\n")
	write("apps/go/foo/server/llm.txt", "# Foo\n- CreateThing\n")
	write("docs/foo/api-reference.md", "| Action | Notes |\n|---|---|\n| `CreateThing` / `DeleteThing` | |\n")
	r, err := services.Parse([]byte(valid))
	require.NoError(t, err)
	problems := strings.Join(services.Check(root, r, services.RegistryFile), "\n")
	assert.Contains(t, problems, "apps/go/foo/server/llm.txt does not mention DeleteThing")
	assert.Contains(t, problems, "must serve llm.txt (serverbase.WithLLMDoc)")
	assert.Contains(t, problems, "must serve llm.txt (SetLLMDoc)")
}

func repoRoot(t *testing.T) string {
	t.Helper()
	// Under Bazel, data files live in the runfiles tree rooted at the workspace.
	for _, dir := range []string{os.Getenv("TEST_SRCDIR") + "/_main", "../../.."} {
		if _, err := os.Stat(filepath.Join(dir, services.RegistryFile)); err == nil {
			return dir
		}
	}
	t.Fatal("cannot locate repository root containing services.yaml")
	return ""
}
