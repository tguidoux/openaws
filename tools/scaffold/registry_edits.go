package scaffold

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/tguidoux/openaws/tools/services"
)

// RegistryEdits updates the files that register an existing service:
// services.yaml, the root BUILD.bazel service_files filegroup, the openaws
// umbrella Chart.yaml + values.yaml, deploy/helm/test.sh, the README
// services table, and (when present) the local compose stack
// (apps/docker_compose/openaws) and examples/openaws/docker-compose.yml. It returns the new content of every file, so --dry-run can
// print it and writing stays uniform.
func RegistryEdits(root string, registry *services.Registry, opts *NewOpts) (map[string][]byte, error) {
	edits := map[string][]byte{}

	read := func(rel string) ([]byte, error) {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", rel, err)
		}
		return data, nil
	}

	// --- services.yaml: append the new service entry ---
	reg, err := read(services.RegistryFile)
	if err != nil {
		return nil, err
	}
	updated, err := appendRegistryEntry(reg, opts)
	if err != nil {
		return nil, err
	}
	edits[services.RegistryFile] = updated

	// --- root BUILD.bazel: add the service_files dep ---
	build, err := read("BUILD.bazel")
	if err != nil {
		return nil, err
	}
	entry := fmt.Sprintf("        \"//apps/go/%s/server:service_files\",\n", opts.Name)
	if !bytes.Contains(build, []byte(strings.TrimSpace(entry))) {
		build, err = insertSorted(build, "//apps/go/", opts.Name, "/server:service_files\",")
		if err != nil {
			return nil, fmt.Errorf("editing BUILD.bazel: %w", err)
		}
	}
	edits["BUILD.bazel"] = build

	// --- deploy/helm/openaws/Chart.yaml: add the dependency ---
	chart, err := read(filepath.Join("deploy", "helm", "openaws", "Chart.yaml"))
	if err != nil {
		return nil, err
	}
	dep := fmt.Sprintf("  - name: %s\n    version: \">=0.0.0-0\"\n    repository: \"file://../%s\"\n    condition: %s.enabled\n", opts.Name, opts.Name, opts.Name)
	if !bytes.Contains(chart, []byte("name: "+opts.Name+"\n")) {
		last := registry.Services[len(registry.Services)-1]
		chart, err = insertAfterLine(chart, fmt.Sprintf("condition: %s.enabled", last.Name), dep)
		if err != nil {
			return nil, fmt.Errorf("editing umbrella Chart.yaml: %w", err)
		}
	}
	edits[filepath.Join("deploy", "helm", "openaws", "Chart.yaml")] = chart

	// --- deploy/helm/openaws/values.yaml: add the enabled flag ---
	umbrellaValues, err := read(filepath.Join("deploy", "helm", "openaws", "values.yaml"))
	if err != nil {
		return nil, err
	}
	val := fmt.Sprintf("\n%s:\n  # -- Install the %s service\n  enabled: false\n  secret:\n    serverSecret: \"\"\n", opts.Name, opts.Name)
	if !bytes.Contains(umbrellaValues, []byte(opts.Name+":")) {
		umbrellaValues = append(append([]byte{}, umbrellaValues...), []byte(val)...)
	}
	edits[filepath.Join("deploy", "helm", "openaws", "values.yaml")] = umbrellaValues

	// --- deploy/helm/test.sh: add to SERVICES ---
	testSh, err := read(filepath.Join("deploy", "helm", "test.sh"))
	if err != nil {
		return nil, err
	}
	if !regexp.MustCompile(`(?m)^SERVICES=\([^\)]*\b` + regexp.QuoteMeta(opts.Name) + `\b`).Match(testSh) {
		testSh, err = addToServicesList(testSh, opts.Name)
		if err != nil {
			return nil, fmt.Errorf("editing deploy/helm/test.sh: %w", err)
		}
	}
	edits[filepath.Join("deploy", "helm", "test.sh")] = testSh

	// --- README.md: add the services table row ---
	readme, err := read("README.md")
	if err != nil {
		return nil, err
	}
	row := fmt.Sprintf("| **%s** | %s | `%s-server` · `ghcr.io/tguidoux/openaws/%s-server` | %d / %d / %d | [docs/%s](docs/%s/README.md) |\n",
		opts.Name, opts.AWS, opts.Name, opts.Name, opts.Ports.API, opts.Ports.UI, opts.Ports.Metrics, opts.Name, opts.Name)
	if !bytes.Contains(readme, []byte(fmt.Sprintf("| **%s** |", opts.Name))) {
		// Insert after the sqs row: services are listed in registry order
		// (ssm, sqs) and new services are appended at the end.
		lines := strings.Split(string(readme), "\n")
		var out []string
		inserted := false
		for _, line := range lines {
			out = append(out, line)
			if strings.HasPrefix(line, "| **sqs**") {
				out = append(out, strings.TrimSuffix(row, "\n"))
				inserted = true
			}
		}
		if !inserted {
			return nil, fmt.Errorf("editing README.md: cannot find the services table")
		}
		readme = []byte(strings.Join(out, "\n"))
	}
	edits["README.md"] = readme

	// --- local compose stack + published compose example: add the service ---
	// Both files are optional (skipped when the repository has none).
	stackImage := fmt.Sprintf("//apps/go/%s/server:%s_server_image_platform_transition_load_docker", opts.Name, opts.Name)
	for _, c := range []struct {
		path, image string
		devStack    bool
	}{
		{filepath.Join("apps", "docker_compose", "openaws", "docker-compose.yml"), opts.Name + "-server:latest", true},
		{filepath.Join("examples", "openaws", "docker-compose.yml"), "ghcr.io/tguidoux/openaws/" + opts.Name + "-server:latest", false},
	} {
		data, err := os.ReadFile(filepath.Join(root, c.path))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", c.path, err)
		}
		if !bytes.Contains(data, []byte("\n  "+opts.Name+":\n")) {
			if data, err = addComposeService(data, opts, c.image, c.devStack); err != nil {
				return nil, fmt.Errorf("editing %s: %w", c.path, err)
			}
		}
		edits[c.path] = data
	}
	stackBuild := filepath.Join("apps", "docker_compose", "openaws", "BUILD.bazel")
	if data, err := os.ReadFile(filepath.Join(root, stackBuild)); err == nil {
		if !bytes.Contains(data, []byte(stackImage)) {
			if data, err = insertImageLabel(data, stackImage); err != nil {
				return nil, fmt.Errorf("editing %s: %w", stackBuild, err)
			}
		}
		edits[stackBuild] = data
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("reading %s: %w", stackBuild, err)
	}

	return edits, nil
}

// addComposeService adds a service registered with the console (shared
// x-openaws environment) before the top-level volumes: key of a compose file,
// and its data volume at the end of the file. The web UI is reached through
// the console: the dev stack binds its port to 127.0.0.1, the published
// example does not publish it, and both restrict its Host names.
func addComposeService(data []byte, opts *NewOpts, image string, devStack bool) ([]byte, error) {
	env := strings.ToUpper(opts.Name)
	uiPort, allowedHosts := "", opts.Name
	if devStack {
		uiPort = fmt.Sprintf("      - \"127.0.0.1:%[1]d:%[1]d\"\n", opts.Ports.UI)
		allowedHosts += ",localhost,127.0.0.1"
	}
	svc := fmt.Sprintf(`  %[1]s:
    image: %[2]s
    ports:
      - "%[3]d:%[3]d"
%[6]s    environment:
      <<: *openaws
      %[5]s__NODEADDRESS: localhost:%[3]d
      %[5]s__SERVERSECRET: ${%[5]s_SERVER_SECRET:-change-me-%[1]s-secret}
      %[5]s__STORAGETYPE: sqlite
      %[5]s__SQLITEPATH: /data/%[1]s.db
      OPENAWS__CONSOLE__APIURL: http://%[1]s:%[3]d
      OPENAWS__CONSOLE__UIURL: http://%[1]s:%[4]d
      UI__ALLOWEDHOSTS: %[7]s
    volumes:
      - %[1]s-data:/data

`, opts.Name, image, opts.Ports.API, opts.Ports.UI, env, uiPort, allowedHosts)
	loc := regexp.MustCompile(`(?m)^volumes:\s*$`).FindIndex(data)
	if loc == nil {
		return nil, fmt.Errorf("cannot find the top-level volumes: key")
	}
	out := append([]byte{}, data[:loc[0]]...)
	out = append(out, []byte(svc)...)
	out = append(out, bytes.TrimRight(data[loc[0]:], "\n")...)
	out = append(out, []byte(fmt.Sprintf("\n  %s-data:\n", opts.Name))...)
	return out, nil
}

// insertImageLabel adds an image load target to the sorted images list of the
// docker_compose stack rule (apps/docker_compose/openaws/BUILD.bazel).
func insertImageLabel(data []byte, label string) ([]byte, error) {
	re := regexp.MustCompile(`(?m)^(\s*)"(//apps/go/[^"]+_load_docker)",$`)
	matches := re.FindAllSubmatchIndex(data, -1)
	if len(matches) == 0 {
		return nil, fmt.Errorf("cannot find the images list")
	}
	indent := string(data[matches[0][2]:matches[0][3]])
	line := indent + "\"" + label + "\",\n"
	insertAt := -1
	for _, m := range matches {
		if string(data[m[4]:m[5]]) > label {
			insertAt = m[0]
			break
		}
	}
	if insertAt < 0 {
		insertAt = matches[len(matches)-1][1] + 1
	}
	out := append([]byte{}, data[:insertAt]...)
	out = append(out, []byte(line)...)
	return append(out, data[insertAt:]...), nil
}

// appendRegistryEntry appends a new service entry at the end of the services
// list in services.yaml (before any following top-level section such as
// components:).
func appendRegistryEntry(data []byte, opts *NewOpts) ([]byte, error) {
	entry := fmt.Sprintf(`
  - name: %s
    title: %s
    aws: %s
    ports:
      api: %d
      ui: %d
      metrics: %d
    images:
      - name: %s-server
        target: //apps/go/%s/server:%s_server_image
`, opts.Name, opts.Title, opts.AWS, opts.Ports.API, opts.Ports.UI, opts.Ports.Metrics, opts.Name, opts.Name, opts.Name)
	start := regexp.MustCompile(`(?m)^services:\s*$`).FindIndex(data)
	if start == nil {
		return nil, fmt.Errorf("services.yaml has no services key")
	}
	// The services list ends at the next top-level key (or comment block
	// introducing one) or at the end of the file.
	end := len(data)
	if next := regexp.MustCompile(`(?m)^(#[^\n]*\n)*[A-Za-z_][\w-]*:`).FindIndex(data[start[1]:]); next != nil {
		end = start[1] + next[0]
	}
	head := bytes.TrimRight(data[:end], "\n")
	tail := data[end:]
	out := append(append([]byte{}, head...), []byte(entry)...)
	if len(tail) > 0 {
		out = append(append(out, '\n'), tail...)
	}
	return out, nil
}

// insertAfterLine inserts text as new line(s) right after the first line
// containing anchor.
func insertAfterLine(data []byte, anchor, text string) ([]byte, error) {
	idx := bytes.Index(data, []byte(anchor))
	if idx < 0 {
		return nil, fmt.Errorf("cannot find anchor %q", anchor)
	}
	end := idx + len(anchor)
	// Extend to the end of the anchor's line so text starts on its own line.
	if nl := bytes.IndexByte(data[end:], '\n'); nl >= 0 {
		end += nl + 1
	} else {
		end = len(data)
	}
	out := make([]byte, 0, len(data)+len(text)+1)
	out = append(out, data[:end]...)
	out = append(out, []byte(text)...)
	if len(text) > 0 && text[len(text)-1] != '\n' {
		out = append(out, '\n')
	}
	out = append(out, data[end:]...)
	return out, nil
}

// addToServicesList appends name inside the SERVICES=(...) list of a
// deploy/helm/test.sh script.
func addToServicesList(data []byte, name string) ([]byte, error) {
	// Group 1 captures everything from "SERVICES=(" up to (not including)
	// the closing ")" of the list.
	re := regexp.MustCompile(`(?m)^(SERVICES=\([^\)]*)\)?`)
	loc := re.FindSubmatchIndex(data)
	if loc == nil {
		return nil, fmt.Errorf("cannot find SERVICES=(...) list")
	}
	end := loc[3] // end of group 1
	out := make([]byte, 0, len(data)+len(name)+1)
	out = append(out, data[:end]...)
	out = append(out, ' ')
	out = append(out, []byte(name)...)
	out = append(out, data[end:]...)
	return out, nil
}

// insertSorted inserts a `//apps/go/<name><suffix>` label line into the
// service_files list of the root BUILD.bazel, keeping the list sorted by
// label (gazelle's bzl language resorts it, so unsorted entries cause a
// permanent diff).
func insertSorted(data []byte, prefix, name, suffix string) ([]byte, error) {
	label := prefix + name + suffix
	// Find every existing "//apps/go/<svc>/server:service_files" entry.
	re := regexp.MustCompile(`(?m)^(\s*)"//apps/go/([a-z0-9]+)/server:service_files",$`)
	matches := re.FindAllSubmatchIndex(data, -1)
	if len(matches) == 0 {
		return nil, fmt.Errorf("cannot find any service_files entry")
	}
	indent := string(data[matches[0][2]:matches[0][3]]) // group 1: the indent
	entryLine := indent + "\"" + label + "\n"

	insertAt := -1
	for _, m := range matches {
		existing := string(data[m[4]:m[5]]) // group 2: the service name
		if existing > name {
			insertAt = m[0]
			break
		}
	}

	if insertAt < 0 {
		// After the last entry.
		last := matches[len(matches)-1]
		end := last[1]
		if nl := bytes.IndexByte(data[end:], '\n'); nl >= 0 {
			end += nl + 1
		}
		out := make([]byte, 0, len(data)+len(entryLine)+1)
		out = append(out, data[:end]...)
		out = append(out, []byte(entryLine)...)
		out = append(out, data[end:]...)
		return out, nil
	}
	out := make([]byte, 0, len(data)+len(entryLine))
	out = append(out, data[:insertAt]...)
	out = append(out, []byte(entryLine)...)
	out = append(out, data[insertAt:]...)
	return out, nil
}

// DryRun prints every generated file and registry edit without writing.
func DryRun(files, edits map[string][]byte) error {
	names := make([]string, 0, len(files)+len(edits))
	for p := range files {
		names = append(names, p)
	}
	for p := range edits {
		names = append(names, p)
	}
	sort.Strings(names)

	for _, p := range names {
		fmt.Printf("─ %s\n", p)
		content, ok := files[p]
		if !ok {
			content = edits[p]
		}
		fmt.Println(string(content))
	}
	fmt.Printf("dry run: %d new files, %d updated files, nothing written\n", len(files), len(edits))
	return nil
}

// WriteFiles writes generated files and registry edits to disk.
func WriteFiles(root string, files, edits map[string][]byte) error {
	for path, content := range files {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return fmt.Errorf("creating directory for %s: %w", path, err)
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(path, ".sh") {
			mode = 0o755
		}
		if err := os.WriteFile(full, content, mode); err != nil {
			return fmt.Errorf("writing %s: %w", path, err)
		}
		fmt.Printf("  + %s\n", path)
	}
	for path, content := range edits {
		full := filepath.Join(root, path)
		if err := os.WriteFile(full, content, 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", path, err)
		}
		fmt.Printf("  ~ %s\n", path)
	}
	return nil
}
