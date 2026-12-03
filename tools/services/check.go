package services

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
)

// requiredFiles must exist for every service, relative to the repository root.
func requiredFiles(s Service) []string {
	return []string{
		filepath.Join(s.ServerDir(), "BUILD.bazel"),
		filepath.Join(s.ServerDir(), "main.go"),
		filepath.Join(s.ServerDir(), "config.yaml"),
		filepath.Join(s.ServerDir(), LLMDocFile),
		filepath.Join(s.ChartDir(), "Chart.yaml"),
		filepath.Join(s.ChartDir(), "values.yaml"),
		filepath.Join(s.ChartDir(), "templates", "all.yaml"),
		filepath.Join(s.ChartDir(), "templates", "NOTES.txt"),
		filepath.Join(s.DocsDir(), "README.md"),
		filepath.Join(s.DocsDir(), "configuration.md"),
		filepath.Join(s.DocsDir(), "AGENTS.md"),
		filepath.Join("examples", s.Name, "README.md"),
	}
}

// requiredConfigSections are the top-level config.yaml sections every service
// has (shared server components), besides its own <name> section.
var requiredConfigSections = []string{
	"server", "log", "health", "ui", "metrics", "environment", "requestLogging", "rateLimit", "auth",
}

// composeFiles are the compose stacks every service is part of: the local
// stack built from source and the example using the released images.
var composeFiles = []string{
	filepath.Join("apps", "docker_compose", "openaws", "docker-compose.yml"),
	filepath.Join("examples", "openaws", "docker-compose.yml"),
}

// composeStackBuild lists the images the local compose stack builds.
var composeStackBuild = filepath.Join("apps", "docker_compose", "openaws", "BUILD.bazel")

type portsConfig struct {
	Server  struct{ Port int } `yaml:"server"`
	UI      struct{ Port int } `yaml:"ui"`
	Metrics struct{ Port int } `yaml:"metrics"`
}

type chartValues struct {
	Image struct {
		Repository string `yaml:"repository"`
	} `yaml:"image"`
	Service struct {
		Ports struct {
			API     int `yaml:"api"`
			UI      int `yaml:"ui"`
			Metrics int `yaml:"metrics"`
		} `yaml:"ports"`
	} `yaml:"service"`
	Config portsConfig `yaml:"config"`
}

type chartFile struct {
	Name         string `yaml:"name"`
	Dependencies []struct {
		Name      string `yaml:"name"`
		Condition string `yaml:"condition"`
	} `yaml:"dependencies"`
}

// Check verifies that the repository at root follows the conventions for
// every service in the registry. It returns one message per problem.
func Check(root string, r *Registry, registry string) []string {
	var problems []string
	add := func(s Service, format string, args ...any) {
		problems = append(problems, fmt.Sprintf("%s: %s", s.Name, fmt.Sprintf(format, args...)))
	}

	umbrella := chartFile{}
	if err := readYAML(filepath.Join(root, "deploy", "helm", "openaws", "Chart.yaml"), &umbrella); err != nil {
		problems = append(problems, err.Error())
	}

	for _, s := range r.Services {
		for _, f := range requiredFiles(s) {
			if _, err := os.Stat(filepath.Join(root, f)); err != nil {
				add(s, "missing %s", f)
			}
		}

		var cfg portsConfig
		if err := readYAML(filepath.Join(root, s.ServerDir(), "config.yaml"), &cfg); err == nil {
			checkPorts(s, "server config.yaml", cfg, add)
		}
		var sections map[string]any
		if err := readYAML(filepath.Join(root, s.ServerDir(), "config.yaml"), &sections); err == nil {
			checkSections(s, "server config.yaml", sections, add)
		}

		checkIAM(root, s, add)
		checkTerraform(root, s, add)
		checkLLMDoc(root, s, add)

		var chart chartFile
		if err := readYAML(filepath.Join(root, s.ChartDir(), "Chart.yaml"), &chart); err == nil {
			if chart.Name != s.Name {
				add(s, "chart name is %q, want %q", chart.Name, s.Name)
			}
			if !hasDependency(chart, "openaws-common", "") {
				add(s, "chart must depend on openaws-common")
			}
		}

		var rawValues struct {
			Config map[string]any `yaml:"config"`
		}
		if err := readYAML(filepath.Join(root, s.ChartDir(), "values.yaml"), &rawValues); err == nil {
			checkSections(s, "chart values config", rawValues.Config, add)
		}

		var values chartValues
		if err := readYAML(filepath.Join(root, s.ChartDir(), "values.yaml"), &values); err == nil {
			checkPorts(s, "chart values config", values.Config, add)
			p := values.Service.Ports
			if p.API != s.Ports.API || p.UI != s.Ports.UI || p.Metrics != s.Ports.Metrics {
				add(s, "chart service.ports %d/%d/%d do not match %s", p.API, p.UI, p.Metrics, registry)
			}
			want := "ghcr.io/tguidoux/openaws/" + s.ServerBinary()
			if values.Image.Repository != want {
				add(s, "chart image.repository is %q, want %q", values.Image.Repository, want)
			}
		}

		if !hasDependency(umbrella, s.Name, s.Name+".enabled") {
			add(s, "deploy/helm/openaws must depend on %s with condition %s.enabled", s.Name, s.Name)
		}

		for _, f := range composeFiles {
			if data, err := os.ReadFile(filepath.Join(root, f)); err == nil && !strings.Contains(string(data), "\n  "+s.Name+":\n") {
				add(s, "%s must run the %s service", f, s.Name)
			}
		}
		if data, err := os.ReadFile(filepath.Join(root, composeStackBuild)); err == nil {
			want := "//apps/go/" + s.Name + "/server:" + s.Name + "_server_image_platform_transition_load_docker"
			if !strings.Contains(string(data), want) {
				add(s, "%s must load %s", composeStackBuild, want)
			}
		}

		build, err := os.ReadFile(filepath.Join(root, s.ServerDir(), "BUILD.bazel"))
		if err == nil {
			for _, want := range []string{`name = "` + s.ServerBinary() + `"`, `name = "` + s.Name + `_server_image"`} {
				if !strings.Contains(string(build), want) {
					add(s, "%s/BUILD.bazel must define %s", s.ServerDir(), want)
				}
			}
		}
	}
	return problems
}

// checkSections reports the shared config sections (and the service's own
// section with its storage backend) missing from a config.
func checkSections(s Service, where string, c map[string]any, add func(Service, string, ...any)) {
	for _, k := range requiredConfigSections {
		if _, ok := c[k]; !ok {
			add(s, "%s has no %s section", where, k)
		}
	}
	section, ok := c[s.Name].(map[string]any)
	if !ok {
		add(s, "%s has no %s section", where, s.Name)
		return
	}
	if _, ok := section["storageType"]; !ok {
		add(s, "%s has no %s.storageType", where, s.Name)
	}
}

func checkPorts(s Service, where string, c portsConfig, add func(Service, string, ...any)) {
	if c.Server.Port != s.Ports.API || c.UI.Port != s.Ports.UI || c.Metrics.Port != s.Ports.Metrics {
		add(s, "%s ports %d/%d/%d do not match registry %d/%d/%d", where,
			c.Server.Port, c.UI.Port, c.Metrics.Port, s.Ports.API, s.Ports.UI, s.Ports.Metrics)
	}
}

func hasDependency(c chartFile, name, condition string) bool {
	for _, d := range c.Dependencies {
		if d.Name == name && (condition == "" || d.Condition == condition) {
			return true
		}
	}
	return false
}

func readYAML(path string, out any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if err := yaml.Unmarshal(data, out); err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	return nil
}

// IAMService is the service that is OpenIAM itself (it authorizes in-process).
const IAMService = "iam"

// checkIAM verifies that a service enforces OpenIAM when openaws.iam.url is
// set: an iam_authorizer.go describing its requests and iamauth.Setup in main.go.
// It also verifies that the web UI requires a sign-in (SetAuth): a UI server
// without it denies every request.
func checkIAM(root string, s Service, add func(Service, string, ...any)) {
	if data, err := os.ReadFile(filepath.Join(root, s.ServerDir(), "main.go")); err == nil && !strings.Contains(string(data), "SetAuth(") {
		add(s, "%s must configure the web UI sign-in (SetAuth with iamauth.UIAuth)", filepath.Join(s.ServerDir(), "main.go"))
	}
	if s.Name == IAMService {
		return
	}
	if _, err := os.Stat(filepath.Join(root, s.ServerDir(), "iam_authorizer.go")); err != nil {
		add(s, "missing %s (OpenIAM resource mapper)", filepath.Join(s.ServerDir(), "iam_authorizer.go"))
	}
	if data, err := os.ReadFile(filepath.Join(root, s.ServerDir(), "main.go")); err == nil && !strings.Contains(string(data), "iamauth.Setup(") {
		add(s, "%s must enforce OpenIAM (iamauth.Setup)", filepath.Join(s.ServerDir(), "main.go"))
	}
}

// checkTerraform verifies that the web UI has the Terraform tab
// (sharedui.TerraformRoutes) and that the tab shows the runnable
// examples/<name>/terraform/main.tf, embedded by the examples/<name>/terraform
// Go package so it cannot drift. A service without hashicorp/aws resources has
// no example and must say why in the tab (TerraformOptions.Unsupported).
func checkTerraform(root string, s Service, add func(Service, string, ...any)) {
	uiDir := filepath.Join(s.ServerDir(), "ui")
	files, _ := filepath.Glob(filepath.Join(root, uiDir, "*.go"))
	var src strings.Builder
	for _, f := range files {
		if data, err := os.ReadFile(f); err == nil {
			src.Write(data)
		}
	}
	ui := src.String()
	if !strings.Contains(ui, "sharedui.TerraformRoutes(") {
		add(s, "%s must serve the Terraform tab (sharedui.TerraformRoutes)", uiDir)
		return
	}
	exampleDir := filepath.Join(s.ExamplesDir(), "terraform")
	if _, err := os.Stat(filepath.Join(root, exampleDir, "main.tf")); err != nil {
		if !strings.Contains(ui, "Unsupported:") {
			add(s, "missing %s (or set TerraformOptions.Unsupported in %s when the service has no hashicorp/aws resources)",
				filepath.Join(exampleDir, "main.tf"), uiDir)
		}
		return
	}
	if _, err := os.Stat(filepath.Join(root, exampleDir, "example.go")); err != nil {
		add(s, "missing %s (embeds main.tf for the Terraform tab)", filepath.Join(exampleDir, "example.go"))
	}
	if !strings.Contains(ui, `"github.com/tguidoux/openaws/examples/`+s.Name+`/terraform"`) {
		add(s, "%s must show %s in the Terraform tab (Example: terraform.MainTF)", uiDir, filepath.Join(exampleDir, "main.tf"))
	}
}

// LLMDocFile is the LLM-oriented API documentation every server embeds and
// serves at /llm.txt (apps/go/<svc>/server/llm.txt).
const LLMDocFile = "llm.txt"

// checkLLMDoc verifies that the server serves its llm.txt (serverbase.WithLLMDoc
// on the API, SetLLMDoc on the UI) and that llm.txt names every action of
// docs/<svc>/api-reference.md, so it is updated with the API.
func checkLLMDoc(root string, s Service, add func(Service, string, ...any)) {
	mainPath := filepath.Join(s.ServerDir(), "main.go")
	if data, err := os.ReadFile(filepath.Join(root, mainPath)); err == nil {
		for _, want := range []string{"serverbase.WithLLMDoc(", "SetLLMDoc("} {
			if !strings.Contains(string(data), want) {
				add(s, "%s must serve %s (%s)", mainPath, LLMDocFile, strings.TrimSuffix(want, "("))
			}
		}
	}
	doc, err := os.ReadFile(filepath.Join(root, s.ServerDir(), LLMDocFile))
	if err != nil {
		return
	}
	ref, err := os.ReadFile(filepath.Join(root, s.DocsDir(), "api-reference.md"))
	if err != nil {
		return
	}
	if missing := MissingActions(string(ref), string(doc)); len(missing) > 0 {
		add(s, "%s does not mention %s from %s: update it with the API",
			filepath.Join(s.ServerDir(), LLMDocFile), strings.Join(missing, ", "), filepath.Join(s.DocsDir(), "api-reference.md"))
	}
}

var (
	actionName = regexp.MustCompile(`^(Abort|Add|Archive|Assume|Attach|Batch|Cancel|Change|Complete|Continue|Copy|` +
		`Create|Delete|Deregister|Describe|Detach|Disable|Enable|Get|Head|Initiate|Label|List|Purge|Put|Receive|` +
		`Register|Remove|Resume|Send|Set|Simulate|Start|Stop|Tag|Terminate|Test|Unarchive|Unlabel|Untag|Update|` +
		`Upload|Validate)[A-Z][A-Za-z0-9]*$`)
	nonIdent = regexp.MustCompile(`[^A-Za-z0-9]+`)
)

// Actions returns the API actions an api-reference.md documents: headings
// that are an action name, and the action names in table columns titled
// Action(s) or Operation(s).
func Actions(apiReference string) []string {
	found := map[string]bool{}
	var actionCols []int
	inTable := false
	for _, line := range strings.Split(apiReference, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "#"):
			inTable = false
			if name := strings.Trim(strings.TrimLeft(line, "# "), "`"); actionName.MatchString(name) {
				found[name] = true
			}
		case strings.HasPrefix(line, "|"):
			cells := strings.Split(strings.Trim(line, "|"), "|")
			if !inTable {
				inTable, actionCols = true, nil
				for i, c := range cells {
					switch strings.ToLower(strings.TrimSpace(c)) {
					case "action", "actions", "operation", "operations":
						actionCols = append(actionCols, i)
					}
				}
				continue
			}
			for _, i := range actionCols {
				if i >= len(cells) {
					continue
				}
				for _, tok := range nonIdent.Split(cells[i], -1) {
					if actionName.MatchString(tok) {
						found[tok] = true
					}
				}
			}
		default:
			inTable = false
		}
	}
	names := make([]string, 0, len(found))
	for n := range found {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// MissingActions returns the actions of apiReference that doc does not
// mention as a whole word.
func MissingActions(apiReference, doc string) []string {
	words := map[string]bool{}
	for _, w := range nonIdent.Split(doc, -1) {
		words[w] = true
	}
	var missing []string
	for _, a := range Actions(apiReference) {
		if !words[a] {
			missing = append(missing, a)
		}
	}
	return missing
}
