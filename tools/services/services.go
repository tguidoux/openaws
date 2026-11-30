// Package services loads the openaws service registry (services.yaml) and
// derives the conventional locations of every service artifact.
package services

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/goccy/go-yaml"
)

// RegistryFile is the registry location relative to the repository root.
const RegistryFile = "services.yaml"

var nameRegex = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// Ports are the default ports of a service.
type Ports struct {
	API     int `yaml:"api"`
	UI      int `yaml:"ui"`
	Metrics int `yaml:"metrics"`
}

// Image is an OCI image released with a service.
type Image struct {
	Name   string `yaml:"name"`
	Target string `yaml:"target"`
}

// Service is one entry of services.yaml.
type Service struct {
	Name   string  `yaml:"name"`
	Title  string  `yaml:"title"`
	AWS    string  `yaml:"aws"`
	Ports  Ports   `yaml:"ports"`
	Images []Image `yaml:"images"`
}

// Registry is the parsed services.yaml.
type Registry struct {
	Services []Service `yaml:"services"`
	// Components are platform pieces that are not AWS services (e.g. the
	// console). They are built and released like services but are not subject
	// to the service conventions.
	Components []Component `yaml:"components"`
}

// Component is a platform component released with its own images and its
// chart at deploy/helm/<name>.
type Component struct {
	Name   string  `yaml:"name"`
	Title  string  `yaml:"title"`
	Images []Image `yaml:"images"`
}

// Releasable returns a Service view of a component so the release tool can
// treat services and components alike.
func (c Component) Releasable() Service {
	return Service{Name: c.Name, Title: c.Title, Images: c.Images}
}

// ServerDir is the server application package.
func (s Service) ServerDir() string { return filepath.Join("apps", "go", s.Name, "server") }

// PkgsDir holds the service domain packages.
func (s Service) PkgsDir() string { return filepath.Join("pkgs", "v1", s.Name) }

// ChartDir is the service Helm chart.
func (s Service) ChartDir() string { return filepath.Join("deploy", "helm", s.Name) }

// DocsDir holds the service documentation.
func (s Service) DocsDir() string { return filepath.Join("docs", s.Name) }

// ExamplesDir holds the service examples.
func (s Service) ExamplesDir() string { return filepath.Join("examples", s.Name) }

// ServerBinary is the server binary name.
func (s Service) ServerBinary() string { return s.Name + "-server" }

// ServerImageTarget is the Bazel label of the server image.
func (s Service) ServerImageTarget() string {
	return fmt.Sprintf("//apps/go/%s/server:%s_server_image", s.Name, s.Name)
}

// TagPrefix is the git tag prefix used for releases, e.g. "sqs/".
func (s Service) TagPrefix() string { return s.Name + "/" }

// Load reads and validates the registry at path.
func Load(path string) (*Registry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return Parse(data)
}

// Parse parses and validates registry content.
func Parse(data []byte) (*Registry, error) {
	var r Registry
	if err := yaml.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("parsing services registry: %w", err)
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return &r, nil
}

// Validate checks names, ports and images for consistency.
func (r *Registry) Validate() error {
	if len(r.Services) == 0 {
		return fmt.Errorf("services registry is empty")
	}
	names := map[string]bool{}
	for _, c := range r.Components {
		if !nameRegex.MatchString(c.Name) || names[c.Name] {
			return fmt.Errorf("invalid or duplicate component name %q", c.Name)
		}
		names[c.Name] = true
		if len(c.Images) == 0 {
			return fmt.Errorf("component %q: at least one image is required", c.Name)
		}
	}
	ports := map[int]string{}
	for _, s := range r.Services {
		if !nameRegex.MatchString(s.Name) {
			return fmt.Errorf("invalid service name %q: must match %s", s.Name, nameRegex)
		}
		if names[s.Name] {
			return fmt.Errorf("duplicate service %q", s.Name)
		}
		names[s.Name] = true
		for label, p := range map[string]int{"api": s.Ports.API, "ui": s.Ports.UI, "metrics": s.Ports.Metrics} {
			if p <= 0 || p > 65535 {
				return fmt.Errorf("service %q: invalid %s port %d", s.Name, label, p)
			}
			if other, ok := ports[p]; ok {
				return fmt.Errorf("service %q: %s port %d already used by %s", s.Name, label, p, other)
			}
			ports[p] = s.Name + "." + label
		}
		if len(s.Images) == 0 {
			return fmt.Errorf("service %q: at least one image is required", s.Name)
		}
		hasServer := false
		for _, img := range s.Images {
			if !strings.HasPrefix(img.Name, s.Name+"-") {
				return fmt.Errorf("service %q: image %q must be prefixed with %q", s.Name, img.Name, s.Name+"-")
			}
			if !strings.HasPrefix(img.Target, "//") || !strings.Contains(img.Target, ":") {
				return fmt.Errorf("service %q: image %q has invalid target %q", s.Name, img.Name, img.Target)
			}
			if img.Name == s.ServerBinary() {
				hasServer = true
				if img.Target != s.ServerImageTarget() {
					return fmt.Errorf("service %q: server image target must be %s", s.Name, s.ServerImageTarget())
				}
			}
		}
		if !hasServer {
			return fmt.Errorf("service %q: missing %s image", s.Name, s.ServerBinary())
		}
	}
	return nil
}

// Get returns the named service.
func (r *Registry) Get(name string) (Service, error) {
	for _, s := range r.Services {
		if s.Name == name {
			return s, nil
		}
	}
	for _, c := range r.Components {
		if c.Name == name {
			return c.Releasable(), nil
		}
	}
	return Service{}, fmt.Errorf("unknown service %q (known: %s)", name, strings.Join(r.Names(), ", "))
}

// Releasables returns every released unit in registry order: the services,
// then the components.
func (r *Registry) Releasables() []Service {
	out := append([]Service{}, r.Services...)
	for _, c := range r.Components {
		out = append(out, c.Releasable())
	}
	return out
}

// Names returns all service names in registry order.
func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.Services))
	for _, s := range r.Services {
		out = append(out, s.Name)
	}
	return out
}
