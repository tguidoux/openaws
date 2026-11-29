// Package scaffold generates a new openaws service from the templates under
// templates/ and registers it in the repository (services.yaml, root
// BUILD.bazel, umbrella chart, deploy/helm/test.sh, README).
package scaffold

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/template"

	"github.com/tguidoux/openaws/tools/services"
)

//go:embed templates
var templates embed.FS

// SvcCtx is the data passed to every template.
type SvcCtx struct {
	// Name is the service name (e.g. "sqs").
	Name string
	// Title is the human title (e.g. "OpenSQS").
	Title string
	// AWS is the AWS service description (e.g. "Simple Queue Service: ...").
	AWS string
	// Ports are the api/ui/metrics ports.
	Ports services.Ports
	// ServerBinary is the server binary name ("<name>-server").
	ServerBinary string
	// ImageRepo is the OCI image repository.
	ImageRepo string
	// Section is the per-service config section name (equals Name).
	Section string
	// SectionCamel is the exported Go identifier for the section ("sqs" -> "Sqs").
	SectionCamel string
	// EnvPrefix is the env var prefix for config overrides (upper-cased name).
	EnvPrefix string
	// TargetPrefix is the X-Amz-Target prefix (e.g. "OpenDummy.").
	TargetPrefix string
	// MetricsPortFallback is the metrics port, kept for template convenience.
	MetricsPortFallback int
}

// NewOpts holds the options of `scaffold new`.
type NewOpts struct {
	// Name is the service name.
	Name string
	// Title is the human title.
	Title string
	// AWS describes the compatible AWS service.
	AWS string
	// Ports are the api/ui/metrics ports (auto-picked when zero).
	Ports services.Ports
	// OutDir generates into a copy of the repository rooted here.
	OutDir string
	// DryRun prints the files instead of writing them.
	DryRun bool
}

// Run creates a new service in the repository rooted at opts.OutDir (or the
// current repository when empty). It refuses when the service already exists.
func Run(opts NewOpts) error {
	root, err := RepoRoot(opts.OutDir)
	if err != nil {
		return err
	}

	registry, err := services.Load(filepath.Join(root, services.RegistryFile))
	if err != nil {
		return fmt.Errorf("reading %s: %w", services.RegistryFile, err)
	}

	if _, err := registry.Get(opts.Name); err == nil {
		return fmt.Errorf("service %q already exists in %s (refusing to overwrite)", opts.Name, services.RegistryFile)
	}
	if err := CheckDirs(root, opts.Name); err != nil {
		return err
	}
	if err := ValidatePorts(&opts.Ports, registry); err != nil {
		return err
	}

	ctx := SvcCtx{
		Name:                opts.Name,
		Title:               opts.Title,
		AWS:                 opts.AWS,
		Ports:               opts.Ports,
		ServerBinary:        opts.Name + "-server",
		ImageRepo:           "ghcr.io/tguidoux/openaws/" + opts.Name + "-server",
		Section:             opts.Name,
		SectionCamel:        camel(opts.Name),
		EnvPrefix:           strings.ToUpper(opts.Name),
		TargetPrefix:        opts.Title + ".",
		MetricsPortFallback: opts.Ports.Metrics,
	}
	files, err := Generate(ctx)
	if err != nil {
		return err
	}

	edits, err := RegistryEdits(root, registry, &opts)
	if err != nil {
		return err
	}

	if opts.DryRun {
		return DryRun(files, edits)
	}
	if err := WriteFiles(root, files, edits); err != nil {
		return err
	}
	fmt.Printf("✅ %s: created %d files, updated %d registry files\n", opts.Name, len(files), len(edits))
	fmt.Printf(`
Next steps:
  bazel test //apps/go/%[1]s/... //pkgs/v1/%[1]s/...   # run the generated tests
  bazel run //tools/services:check    # verify the conventions
  bazel run //apps/go/%[1]s/server:%[1]s-server         # start it (UI: /credentials to create access keys)
  git add apps/go/%[1]s pkgs/v1/%[1]s deploy/helm/%[1]s docs/%[1]s examples/%[1]s services.yaml BUILD.bazel deploy/helm/openaws deploy/helm/test.sh README.md apps/docker_compose/openaws examples/openaws
`, opts.Name)
	return nil
}

var nameRegex = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// camel converts a snake/lower name to an exported Go identifier:
// "sqs" -> "Sqs", "s3v2" -> "S3v2", "dynamodb" -> "Dynamodb".
func camel(name string) string {
	if name == "" {
		return name
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// ValidateName checks that a service name is usable.
func ValidateName(name string) error {
	if !nameRegex.MatchString(name) {
		return fmt.Errorf("invalid service name %q: must match %s", name, nameRegex)
	}
	if name == "openaws" || name == "common" {
		return fmt.Errorf("%q is a reserved name", name)
	}
	return nil
}

// ParsePorts parses "api,ui,metrics" (e.g. "9400,9401,9402").
func ParsePorts(s string) (services.Ports, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 3 {
		return services.Ports{}, fmt.Errorf("expected api,ui,metrics, got %q", s)
	}
	var p [3]int
	for i, part := range parts {
		v, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || v <= 0 || v > 65535 {
			return services.Ports{}, fmt.Errorf("invalid port %q", part)
		}
		p[i] = v
	}
	return services.Ports{API: p[0], UI: p[1], Metrics: p[2]}, nil
}

// ValidatePorts checks explicit ports and auto-picks the next free triple
// when any is unset, writing the result back to p.
func ValidatePorts(p *services.Ports, r *services.Registry) error {
	if p.API != 0 && p.UI != 0 && p.Metrics != 0 {
		return nil
	}
	ports, err := NextPorts(r)
	if err != nil {
		return err
	}
	if p.API == 0 {
		p.API = ports.API
	}
	if p.UI == 0 {
		p.UI = ports.UI
	}
	if p.Metrics == 0 {
		p.Metrics = ports.Metrics
	}
	return nil
}

// NextPorts picks the first free api/ui/metrics triple for the next service.
// Ports are allocated in blocks of three following the largest existing api
// port, matching the ssm (9330-9332) and sqs (9324-9326) pattern: the next
// block starts ten above the previous one.
func NextPorts(r *services.Registry) (services.Ports, error) {
	maxAPI := 0
	used := map[int]bool{}
	for _, s := range r.Services {
		used[s.Ports.API], used[s.Ports.UI], used[s.Ports.Metrics] = true, true, true
		if s.Ports.API > maxAPI {
			maxAPI = s.Ports.API
		}
	}
	base := maxAPI
	if base == 0 {
		base = 9300
	} else {
		base = (maxAPI/10 + 1) * 10
	}
	for base < 65534 {
		if !used[base] && !used[base+1] && !used[base+2] {
			return services.Ports{API: base, UI: base + 1, Metrics: base + 2}, nil
		}
		base += 3
	}
	return services.Ports{}, fmt.Errorf("no free port triple below 65535")
}

// CheckDirs refuses to overwrite an existing service directory layout.
func CheckDirs(root, name string) error {
	for _, dir := range []string{
		filepath.Join("apps", "go", name),
		filepath.Join("pkgs", "v1", name),
		filepath.Join("deploy", "helm", name),
		filepath.Join("docs", name),
		filepath.Join("examples", name),
	} {
		if _, err := os.Stat(filepath.Join(root, dir)); err == nil {
			return fmt.Errorf("%s already exists (refusing to overwrite)", dir)
		}
	}
	return nil
}

// RepoRoot resolves the repository root: outDir when given, the nearest
// ancestor containing services.yaml otherwise.
func RepoRoot(outDir string) (string, error) {
	if outDir != "" {
		return outDir, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(wd, services.RegistryFile)); err == nil {
			return wd, nil
		}
		parent := filepath.Dir(wd)
		if parent == wd {
			return "", fmt.Errorf("cannot find %s: run from the repository or pass --out", services.RegistryFile)
		}
		wd = parent
	}
}

// Generate renders every template file under templates/ into map[path]content.
func Generate(ctx SvcCtx) (map[string][]byte, error) {
	out := map[string][]byte{}
	err := fs.WalkDir(templates, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := templates.ReadFile(path)
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(path, "templates/")
		content, err := render(name, string(data), ctx)
		if err != nil {
			return fmt.Errorf("rendering %s: %w", name, err)
		}
		dest := Destination(name, ctx.Name)
		if filepath.Base(dest) == "BUILD.bazel" {
			// The position of //pkgs/v1/<name> depends on the service name;
			// keep the output identical to what gazelle would write.
			content = SortBazelLists(content)
		}
		if strings.HasSuffix(dest, ".go") {
			// Import order depends on the service name, so normalise it.
			if content, err = format.Source(content); err != nil {
				return fmt.Errorf("formatting %s: %w", dest, err)
			}
		}
		out[dest] = content
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no templates found under templates/")
	}
	return out, nil
}

// SortBazelLists sorts consecutive one-label-per-line string list entries
// (e.g. deps), the order buildifier and gazelle use.
func SortBazelLists(content []byte) []byte {
	lines := strings.Split(string(content), "\n")
	isEntry := func(l string) bool {
		t := strings.TrimSpace(l)
		return strings.HasPrefix(t, "\"") && strings.HasSuffix(t, "\",")
	}
	for i := 0; i < len(lines); {
		if !isEntry(lines[i]) {
			i++
			continue
		}
		j := i
		for j < len(lines) && isEntry(lines[j]) {
			j++
		}
		sort.SliceStable(lines[i:j], func(a, b int) bool {
			return bazelLabelLess(strings.TrimSpace(lines[i+a]), strings.TrimSpace(lines[i+b]))
		})
		i = j
	}
	return []byte(strings.Join(lines, "\n"))
}

// bazelLabelLess orders labels like buildifier: local (":x") first, then
// "//" labels, then external ("@") ones, each group alphabetically.
func bazelLabelLess(a, b string) bool {
	rank := func(s string) int {
		switch {
		case strings.HasPrefix(s, "\":"):
			return 0
		case strings.HasPrefix(s, "\"//"):
			return 1
		case strings.HasPrefix(s, "\"@"):
			return 2
		}
		return 0
	}
	if ra, rb := rank(a), rank(b); ra != rb {
		return ra < rb
	}
	// Compare the package before the target, so "//x/kv:lib" sorts before
	// "//x/kv/badger:lib" (as buildifier does).
	pa, ta, _ := strings.Cut(a, ":")
	pb, tb, _ := strings.Cut(b, ":")
	if pa != pb {
		return pa < pb
	}
	return ta < tb
}

// Destination maps a template file name to its output path. Template files
// carry a ".tmpl" suffix (so go:embed can carry .go/.bazel templates) and use
// the literal "svc_" placeholder for the service name (go:embed skips
// directories starting with "." or "_", and cannot embed directory names
// containing "<" or ">").
func Destination(name, svc string) string {
	path := strings.TrimSuffix(name, ".tmpl")
	return strings.ReplaceAll(path, "svc_", svc)
}

// render executes one template.
func render(name, text string, ctx SvcCtx) ([]byte, error) {
	t, err := template.New(name).Parse(text)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, ctx); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
