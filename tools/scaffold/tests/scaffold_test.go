package tests

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/tools/scaffold"
	"github.com/tguidoux/openaws/tools/services"
)

// fakeRepo writes a minimal repository layout (services.yaml, BUILD.bazel,
// umbrella chart, test.sh, README) into a temp dir and returns its path.
func fakeRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, content string) {
		path := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	write("services.yaml", `services:
  - name: ssm
    title: OpenSSM
    aws: Systems Manager
    ports:
      api: 9330
      ui: 9331
      metrics: 9332
    images:
      - name: ssm-server
        target: //apps/go/ssm/server:ssm_server_image
  - name: sqs
    title: OpenSQS
    aws: Simple Queue Service
    ports:
      api: 9324
      ui: 9325
      metrics: 9326
    images:
      - name: sqs-server
        target: //apps/go/sqs/server:sqs_server_image
`)
	write("BUILD.bazel", `filegroup(
    name = "service_files",
    srcs = ["services.yaml"] + [
        "//apps/go/sqs/server:service_files",
        "//apps/go/ssm/server:service_files",
    ],
)
`)
	write(filepath.Join("deploy", "helm", "openaws", "Chart.yaml"), `apiVersion: v2
name: openaws
dependencies:
  - name: ssm
    version: ">=0.0.0-0"
    repository: "file://../ssm"
    condition: ssm.enabled
  - name: sqs
    version: ">=0.0.0-0"
    repository: "file://../sqs"
    condition: sqs.enabled
`)
	write(filepath.Join("deploy", "helm", "openaws", "values.yaml"), `ssm:
  enabled: false
  secret:
    serverSecret: ""

sqs:
  enabled: false
  secret:
    serverSecret: ""
`)
	write(filepath.Join("deploy", "helm", "test.sh"), "#!/usr/bin/env bash\nSERVICES=(ssm sqs)\n")
	write("README.md", `| Service | AWS equivalent | Binary / image | Default ports (API / UI / metrics) | Docs |
|---------|----------------|----------------|-------------------------------------|------|
| **ssm** | Systems Manager | ssm-server | 9330 / 9331 / 9332 | [docs/ssm](docs/ssm/README.md) |
| **sqs** | Simple Queue Service | sqs-server | 9324 / 9325 / 9326 | [docs/sqs](docs/sqs/README.md) |
`)
	write(filepath.Join("apps", "docker_compose", "openaws", "BUILD.bazel"), `docker_compose(
    name = "stack",
    images = [
        "//apps/go/sqs/server:sqs_server_image_platform_transition_load_docker",
        "//apps/go/ssm/server:ssm_server_image_platform_transition_load_docker",
    ],
)
`)
	compose := `x-openaws: &openaws
  OPENAWS__TOKEN: tok

services:
  sqs:
    image: sqs-server:latest

volumes:
  sqs-data:
`
	write(filepath.Join("apps", "docker_compose", "openaws", "docker-compose.yml"), compose)
	write(filepath.Join("examples", "openaws", "docker-compose.yml"), compose)
	return dir
}

// ctxFor builds the template context for a service.
func ctxFor(name string, ports services.Ports) scaffold.SvcCtx {
	return scaffold.SvcCtx{
		Name:                name,
		Title:               "Open" + strings.ToUpper(name[:1]) + name[1:],
		AWS:                 "Test Service",
		Ports:               ports,
		ServerBinary:        name + "-server",
		ImageRepo:           "ghcr.io/tguidoux/openaws/" + name + "-server",
		Section:             name,
		SectionCamel:        strings.ToUpper(name[:1]) + name[1:],
		EnvPrefix:           strings.ToUpper(name),
		TargetPrefix:        "Open" + strings.ToUpper(name[:1]) + name[1:] + ".",
		MetricsPortFallback: ports.Metrics,
	}
}

func TestNextPorts(t *testing.T) {
	reg := &services.Registry{Services: []services.Service{
		{Name: "sqs", Ports: services.Ports{API: 9324, UI: 9325, Metrics: 9326}},
		{Name: "ssm", Ports: services.Ports{API: 9330, UI: 9331, Metrics: 9332}},
	}}
	ports, err := scaffold.NextPorts(reg)
	require.NoError(t, err)
	assert.Equal(t, services.Ports{API: 9340, UI: 9341, Metrics: 9342}, ports)

	// Empty registry starts at 9300.
	ports, err = scaffold.NextPorts(&services.Registry{})
	require.NoError(t, err)
	assert.Equal(t, services.Ports{API: 9300, UI: 9301, Metrics: 9302}, ports)
}

func TestGenerate_RendersAllConventions(t *testing.T) {
	files, err := scaffold.Generate(ctxFor("dummy", services.Ports{API: 9400, UI: 9401, Metrics: 9402}))
	require.NoError(t, err)

	// Every convention artifact must be generated.
	for _, want := range []string{
		filepath.Join("apps", "go", "dummy", "server", "main.go"),
		filepath.Join("apps", "go", "dummy", "server", "config.go"),
		filepath.Join("apps", "go", "dummy", "server", "config.yaml"),
		filepath.Join("apps", "go", "dummy", "server", "BUILD.bazel"),
		filepath.Join("apps", "go", "dummy", "server", "auth_middleware.go"),
		filepath.Join("apps", "go", "dummy", "server", "storage.go"),
		filepath.Join("apps", "go", "dummy", "server", "ui", "server.go"),
		filepath.Join("apps", "go", "dummy", "server", "ui", "templates", "index.html"),
		filepath.Join("apps", "go", "dummy", "server", "ui", "tests", "ui_test.go"),
		filepath.Join("apps", "go", "dummy", "server", "handlers", "handlers.go"),
		filepath.Join("apps", "go", "dummy", "server", "handlers", "metrics.go"),
		filepath.Join("apps", "go", "dummy", "server", "handlers", "BUILD.bazel"),
		filepath.Join("apps", "go", "dummy", "server", "handlers", "tests", "handlers_test.go"),
		filepath.Join("apps", "go", "dummy", "server", "handlers", "tests", "BUILD.bazel"),
		filepath.Join("pkgs", "v1", "dummy", "engine.go"),
		filepath.Join("pkgs", "v1", "dummy", "BUILD.bazel"),
		filepath.Join("pkgs", "v1", "dummy", "tests", "engine_test.go"),
		filepath.Join("pkgs", "v1", "dummy", "tests", "BUILD.bazel"),
		filepath.Join("deploy", "helm", "dummy", "Chart.yaml"),
		filepath.Join("deploy", "helm", "dummy", "values.yaml"),
		filepath.Join("deploy", "helm", "dummy", "templates", "all.yaml"),
		filepath.Join("deploy", "helm", "dummy", "templates", "NOTES.txt"),
		filepath.Join("docs", "dummy", "README.md"),
		filepath.Join("docs", "dummy", "configuration.md"),
		filepath.Join("docs", "dummy", "AGENTS.md"),
		filepath.Join("examples", "dummy", "README.md"),
		filepath.Join("examples", "dummy", "docker-compose", "docker-compose.yml"),
		filepath.Join("examples", "dummy", "kubernetes", "k8s.yaml"),
		filepath.Join("examples", "dummy", "commands", "quick-start.sh"),
	} {
		require.Contains(t, files, want, "missing generated file %s", want)
	}

	// No unreplaced placeholders survive rendering. (Helm templates like
	// templates/all.yaml legitimately contain {{ ... }} after rendering, so
	// the check targets the scaffold's own placeholders.)
	for path, content := range files {
		require.False(t, bytes.Contains(content, []byte("svc_")), "%s contains unrendered svc_ placeholder", path)
		require.False(t, bytes.Contains(content, []byte(".tmpl")), "%s contains unrendered .tmpl suffix", path)
	}

	// The generated server builds on the shared components instead of
	// carrying its own copies.
	for _, shared := range []string{"pkgs/v1/server/middleware", "pkgs/v1/server/health", "pkgs/v1/server/metrics", "pkgs/v1/common/credentials", "pkgs/v1/common/kv/postgres"} {
		require.Contains(t, string(files[filepath.Join("apps", "go", "dummy", "server", "main.go")])+string(files[filepath.Join("apps", "go", "dummy", "server", "auth_middleware.go")])+string(files[filepath.Join("apps", "go", "dummy", "server", "storage.go")]), shared)
	}

	// Port and name substitution.
	assert.Contains(t, string(files[filepath.Join("apps", "go", "dummy", "server", "config.yaml")]), "port: 9400")
	assert.Contains(t, string(files[filepath.Join("deploy", "helm", "dummy", "values.yaml")]), "api: 9400")
	assert.Contains(t, string(files[filepath.Join("apps", "go", "dummy", "server", "BUILD.bazel")]), `name = "dummy-server"`)
	assert.Contains(t, string(files[filepath.Join("apps", "go", "dummy", "server", "BUILD.bazel")]), `name = "dummy_server_image"`)
	assert.Contains(t, string(files[filepath.Join("deploy", "helm", "dummy", "Chart.yaml")]), "name: dummy")

	// Every service has the same config sections as ssm/sqs/cloudwatch/tickets/flags.
	for _, section := range []string{"requestLogging:", "rateLimit:", "auth:", "storageType:", "badgerPath:", "postgresDsn:"} {
		assert.Contains(t, string(files[filepath.Join("apps", "go", "dummy", "server", "config.yaml")]), section)
	}
	assert.Contains(t, string(files[filepath.Join("examples", "dummy", "docker-compose", "docker-compose.yml")]), "${DUMMY_SERVER_SECRET:-")
	assert.Contains(t, string(files[filepath.Join("deploy", "helm", "dummy", "templates", "NOTES.txt")]), "OpenDummy has been deployed!")
}

func TestGenerate_UnknownActionReturnsAWSError(t *testing.T) {
	files, err := scaffold.Generate(ctxFor("dummy", services.Ports{API: 9400, UI: 9401, Metrics: 9402}))
	require.NoError(t, err)
	handlers := string(files[filepath.Join("apps", "go", "dummy", "server", "handlers", "handlers.go")])
	assert.Contains(t, handlers, "UnknownOperationException")
	assert.Contains(t, handlers, `Type    string `+"`"+`json:"__type"`+"`")
}

func TestGenerate_ConfigSectionIsExported(t *testing.T) {
	// The config section field must be an exported Go identifier with the
	// service name as its yaml tag, or the YAML loader silently ignores it.
	files, err := scaffold.Generate(ctxFor("dummy", services.Ports{API: 9400, UI: 9401, Metrics: 9402}))
	require.NoError(t, err)
	config := string(files[filepath.Join("apps", "go", "dummy", "server", "config.go")])
	assert.Contains(t, config, "Dummy DummyConfig `yaml:\"dummy\"`")
	assert.NotContains(t, config, "dummy dummyConfig")
}

func TestRegistryEdits(t *testing.T) {
	dir := fakeRepo(t)
	registry, err := services.Load(filepath.Join(dir, services.RegistryFile))
	require.NoError(t, err)

	opts := &scaffold.NewOpts{Name: "dummy", Title: "OpenDummy", AWS: "AWS Dummy Service",
		Ports: services.Ports{API: 9400, UI: 9401, Metrics: 9402}}
	edits, err := scaffold.RegistryEdits(dir, registry, opts)
	require.NoError(t, err)

	// services.yaml gains the entry and still parses.
	newReg, err := services.Parse(edits[services.RegistryFile])
	require.NoError(t, err)
	svc, err := newReg.Get("dummy")
	require.NoError(t, err)
	assert.Equal(t, "OpenDummy", svc.Title)
	assert.Equal(t, services.Ports{API: 9400, UI: 9401, Metrics: 9402}, svc.Ports)
	assert.Equal(t, "//apps/go/dummy/server:dummy_server_image", svc.Images[0].Target)

	// BUILD.bazel gains the service_files dep, sorted with the other entries
	// (gazelle resorts the list, so insertion order must be alphabetical).
	build := string(edits["BUILD.bazel"])
	assert.Contains(t, build, "//apps/go/dummy/server:service_files")
	dummyIdx := strings.Index(build, "//apps/go/dummy/server:service_files")
	sqsIdx := strings.Index(build, "//apps/go/sqs/server:service_files")
	ssmIdx := strings.Index(build, "//apps/go/ssm/server:service_files")
	assert.Less(t, dummyIdx, sqsIdx)
	assert.Less(t, sqsIdx, ssmIdx)

	// Umbrella chart gains the dependency with the right condition.
	chart := string(edits[filepath.Join("deploy", "helm", "openaws", "Chart.yaml")])
	assert.Contains(t, chart, "name: dummy")
	assert.Contains(t, chart, "condition: dummy.enabled")
	assert.Contains(t, chart, "file://../dummy")

	// Umbrella values gain the enabled flag.
	assert.Contains(t, string(edits[filepath.Join("deploy", "helm", "openaws", "values.yaml")]),
		"dummy:\n  # -- Install the dummy service\n  enabled: false")

	// test.sh gains the service.
	assert.Contains(t, string(edits[filepath.Join("deploy", "helm", "test.sh")]), "SERVICES=(ssm sqs dummy)")

	// README gains the table row.
	assert.Contains(t, string(edits["README.md"]), "| **dummy** | AWS Dummy Service |")

	// The local compose stack builds and runs the new image, registered with the console.
	stack := string(edits[filepath.Join("apps", "docker_compose", "openaws", "BUILD.bazel")])
	dummyImg := strings.Index(stack, "//apps/go/dummy/server:dummy_server_image_platform_transition_load_docker")
	require.GreaterOrEqual(t, dummyImg, 0)
	assert.Less(t, dummyImg, strings.Index(stack, "//apps/go/sqs/server:"))
	for path, image := range map[string]string{
		filepath.Join("apps", "docker_compose", "openaws", "docker-compose.yml"): "image: dummy-server:latest",
		filepath.Join("examples", "openaws", "docker-compose.yml"):               "image: ghcr.io/tguidoux/openaws/dummy-server:latest",
	} {
		compose := string(edits[path])
		assert.Contains(t, compose, "\n  dummy:\n    "+image+"\n", path)
		assert.Contains(t, compose, "DUMMY__SERVERSECRET", path)
		assert.Contains(t, compose, "OPENAWS__CONSOLE__APIURL: http://dummy:9400", path)
		assert.Less(t, strings.Index(compose, "  dummy:"), strings.Index(compose, "\nvolumes:"), path)
		assert.True(t, strings.HasSuffix(compose, "  sqs-data:\n  dummy-data:\n"), path)
	}
}

func TestValidateName(t *testing.T) {
	assert.NoError(t, scaffold.ValidateName("dummy"))
	assert.NoError(t, scaffold.ValidateName("s3v2"))
	assert.Error(t, scaffold.ValidateName("Dummy"))
	assert.Error(t, scaffold.ValidateName("1abc"))
	assert.Error(t, scaffold.ValidateName("with-hyphen"))
	assert.Error(t, scaffold.ValidateName(""))
	assert.Error(t, scaffold.ValidateName("openaws"))
}

func TestGenerate_RefusesOverwrite(t *testing.T) {
	dir := fakeRepo(t)
	// Pre-create a service directory: CheckDirs must refuse.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "apps", "go", "dummy"), 0o755))
	err := scaffold.CheckDirs(dir, "dummy")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing to overwrite")
}

func TestSortBazelLists_MatchesGazelleOrder(t *testing.T) {
	in := []byte(`deps = [
        "//pkgs/v1/common/kv/badger:go_default_library",
        "//pkgs/v1/common/kv:go_default_library",
        "//pkgs/v1/zeta:go_default_library",
        "@org_x//:go_default_library",
        "//pkgs/v1/server/tls:go_default_library",
        ":local",
    ],
    srcs = [
        "main.go",
        "config.go",
    ],`)
	want := `deps = [
        ":local",
        "//pkgs/v1/common/kv:go_default_library",
        "//pkgs/v1/common/kv/badger:go_default_library",
        "//pkgs/v1/server/tls:go_default_library",
        "//pkgs/v1/zeta:go_default_library",
        "@org_x//:go_default_library",
    ],
    srcs = [
        "config.go",
        "main.go",
    ],`
	assert.Equal(t, want, string(scaffold.SortBazelLists(in)))
}

func TestRegistryEditAddsServiceBeforeComponents(t *testing.T) {
	root := t.TempDir()
	registry := `services:
  - name: sqs
    ports: {api: 9324, ui: 9325, metrics: 9326}
    images:
      - name: sqs-server
        target: //apps/go/sqs/server:sqs_server_image

# Platform components.
components:
  - name: console
    images:
      - name: console
        target: //apps/go/console/server:console_image
`
	for path, content := range map[string]string{
		"services.yaml":                   registry,
		"BUILD.bazel":                     "srcs = [\n        \"//apps/go/sqs/server:service_files\",\n    ],\n",
		"deploy/helm/openaws/Chart.yaml":  "dependencies:\n  - name: sqs\n    condition: sqs.enabled\n",
		"deploy/helm/openaws/values.yaml": "sqs:\n  enabled: false\n",
		"deploy/helm/test.sh":             "SERVICES=(sqs)\n",
		"README.md":                       "| **sqs** | x |\n",
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, path), []byte(content), 0o644))
	}
	reg, err := services.Parse([]byte(registry))
	require.NoError(t, err)
	edits, err := scaffold.RegistryEdits(root, reg, &scaffold.NewOpts{Name: "dummy", Title: "OpenDummy", AWS: "x", Ports: services.Ports{API: 9340, UI: 9341, Metrics: 9342}})
	require.NoError(t, err)

	updated, err := services.Parse(edits["services.yaml"])
	require.NoError(t, err)
	assert.Equal(t, []string{"sqs", "dummy"}, updated.Names())
	require.Len(t, updated.Components, 1)
	assert.Equal(t, "console", updated.Components[0].Name)
}
