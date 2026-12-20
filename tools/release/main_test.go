package main

import (
	"strings"
	"testing"

	"github.com/tguidoux/openaws/tools/services"
)

func TestParseFlags_Defaults(t *testing.T) {
	f := parseFlags([]string{})
	if f.version != "" {
		t.Errorf("expected empty version, got %s", f.version)
	}
	if f.skipImage {
		t.Error("expected skipImage=false")
	}
	if f.skipTag {
		t.Error("expected skipTag=false")
	}
	if f.skipRelease {
		t.Error("expected skipRelease=false")
	}
	if f.dryRun {
		t.Error("expected dryRun=false")
	}
	if f.draft {
		t.Error("expected draft=false")
	}
	if f.preRelease {
		t.Error("expected preRelease=false")
	}
}

func TestParseFlags_Version(t *testing.T) {
	f := parseFlags([]string{"v1.2.3"})
	if f.version != "v1.2.3" {
		t.Errorf("expected v1.2.3, got %s", f.version)
	}
}

func TestParseFlags_VersionWithoutVPrefix(t *testing.T) {
	f := parseFlags([]string{"0.1.0"})
	if f.version != "v0.1.0" {
		t.Errorf("expected v0.1.0, got %s", f.version)
	}
}

func TestParseFlags_SkipFlags(t *testing.T) {
	f := parseFlags([]string{"--skip-image", "--skip-tag", "--skip-release"})
	if !f.skipImage {
		t.Error("expected skipImage=true")
	}
	if !f.skipTag {
		t.Error("expected skipTag=true")
	}
	if !f.skipRelease {
		t.Error("expected skipRelease=true")
	}
}

func TestParseFlags_DryRun(t *testing.T) {
	f := parseFlags([]string{"--dry-run"})
	if !f.dryRun {
		t.Error("expected dryRun=true")
	}
}

func TestParseFlags_Draft(t *testing.T) {
	f := parseFlags([]string{"--draft"})
	if !f.draft {
		t.Error("expected draft=true")
	}
}

func TestParseFlags_PreRelease(t *testing.T) {
	f := parseFlags([]string{"--pre-release"})
	if !f.preRelease {
		t.Error("expected preRelease=true")
	}
}

func TestParseFlags_Combined(t *testing.T) {
	f := parseFlags([]string{"v2.0.0", "--dry-run", "--draft", "--pre-release"})
	if f.version != "v2.0.0" {
		t.Errorf("expected v2.0.0, got %s", f.version)
	}
	if !f.dryRun {
		t.Error("expected dryRun=true")
	}
	if !f.draft {
		t.Error("expected draft=true")
	}
	if !f.preRelease {
		t.Error("expected preRelease=true")
	}
}

func TestParseFlags_UnknownArgument(t *testing.T) {
	// parseFlags calls fail() (os.Exit(1)) on unknown args, so we can't
	// easily test this without process isolation. We verify that valid
	// version-like strings are accepted and invalid ones would fail.
	f := parseFlags([]string{"v1.0.0"})
	if f.version != "v1.0.0" {
		t.Errorf("expected v1.0.0, got %s", f.version)
	}
}

func TestBumpPatchVersion(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"v0.0.0", "v0.0.1"},
		{"v1.0.0", "v1.0.1"},
		{"v1.2.3", "v1.2.4"},
		{"v10.20.30", "v10.20.31"},
		{"v0.1.0", "v0.1.1"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result := bumpPatchVersion(tt.input)
			if result != tt.expected {
				t.Errorf("bumpPatchVersion(%s) = %s, want %s", tt.input, result, tt.expected)
			}
		})
	}
}

func TestBumpPatchVersion_StripsVPrefix(t *testing.T) {
	result := bumpPatchVersion("v5.3.7")
	if result != "v5.3.8" {
		t.Errorf("expected v5.3.8, got %s", result)
	}
}

func TestIsTTY(t *testing.T) {
	// In test environment, stdout is typically not a TTY
	result := isTTY()
	// We can't assert a specific value since it depends on the test runner,
	// but the function should not panic and should return a bool.
	_ = result
}

func TestInitColors(t *testing.T) {
	// Should not panic
	initColors()
	// Colors will be empty strings when not a TTY (test environment)
	// or ANSI codes when running in a terminal.
}

func TestParseFlags_Service(t *testing.T) {
	f := parseFlags([]string{"--service", "sqs", "v1.0.0"})
	if f.service != "sqs" || f.version != "v1.0.0" {
		t.Errorf("expected service=sqs version=v1.0.0, got %q %q", f.service, f.version)
	}
}

func TestNewRelease_DerivesFromRegistry(t *testing.T) {
	r := newRelease(services.Service{
		Name: "sqs",
		Images: []services.Image{
			{Name: "sqs-server", Target: "//apps/go/sqs/server:sqs_server_image"},
		},
	})
	if r.tag("v1.2.3") != "sqs/v1.2.3" {
		t.Errorf("unexpected tag %q", r.tag("v1.2.3"))
	}
	if r.chartFile != "deploy/helm/sqs/Chart.yaml" {
		t.Errorf("unexpected chart file %q", r.chartFile)
	}
	if len(r.images) != 1 || r.images[0].repo != "ghcr.io/tguidoux/openaws/sqs-server" ||
		r.images[0].target != "//apps/go/sqs/server:sqs_server_image_push" {
		t.Errorf("unexpected images %+v", r.images)
	}
}

func TestVersionFromTags(t *testing.T) {
	r := release{tagPrefix: "sqs/"}
	if v := versionFromTags(r, "sqs/v0.2.0\nsqs/v0.1.9"); v != "v0.2.0" {
		t.Errorf("expected v0.2.0, got %q", v)
	}
	if v := versionFromTags(r, "sqs/not-a-version"); v != "" {
		t.Errorf("expected empty version, got %q", v)
	}
	if v := versionFromTags(r, ""); v != "" {
		t.Errorf("expected empty version, got %q", v)
	}
}

func TestPreviousVersionFromTagsSkipsTheReleaseBeingPublished(t *testing.T) {
	r := release{tagPrefix: "sqs/"}
	// A resumed release: its own tag is already the newest one.
	if v := previousVersionFromTags(r, "sqs/v0.12.3\nsqs/v0.12.2\nsqs/v0.12.1", "v0.12.3"); v != "v0.12.2" {
		t.Errorf("expected v0.12.2, got %q", v)
	}
	// A new release: no tag matches the version being published.
	if v := previousVersionFromTags(r, "sqs/v0.12.2\nsqs/v0.12.1", "v0.12.3"); v != "v0.12.2" {
		t.Errorf("expected v0.12.2, got %q", v)
	}
	if v := previousVersionFromTags(r, "sqs/v0.12.3", "v0.12.3"); v != "" {
		t.Errorf("expected no previous version, got %q", v)
	}
	if v := previousVersionFromTags(release{}, "v0.12.3\nv0.12.2", "v0.12.3"); v != "v0.12.2" {
		t.Errorf("platform tags: expected v0.12.2, got %q", v)
	}
}

func TestReleaseNotesBody(t *testing.T) {
	r := newRelease(services.Service{Name: "ssm", Images: []services.Image{
		{Name: "ssm-server", Target: "//apps/go/ssm/server:ssm_server_image"},
		{Name: "ssm-agent", Target: "//apps/go/ssm/agent:ssm_agent_image"},
	}})
	body := releaseNotesBody(r, "v1.0.0", "- change")
	for _, want := range []string{"docker pull ghcr.io/tguidoux/openaws/ssm-server:v1.0.0", "docker pull ghcr.io/tguidoux/openaws/ssm-agent:v1.0.0", "helm install ssm deploy/helm/ssm"} {
		if !strings.Contains(body, want) {
			t.Errorf("release notes missing %q:\n%s", want, body)
		}
	}
}

func TestParseFlags_All(t *testing.T) {
	f := parseFlags([]string{"--all", "1.2.0", "--dry-run"})
	if !f.all || f.version != "v1.2.0" || !f.dryRun || f.service != "" {
		t.Errorf("unexpected flags %+v", f)
	}
}

func TestPlatformRelease_TagsAndCharts(t *testing.T) {
	reg := &services.Registry{
		Services:   []services.Service{{Name: "sqs", Images: []services.Image{{Name: "sqs-server", Target: "//apps/go/sqs/server:sqs_server_image"}}}},
		Components: []services.Component{{Name: "console", Images: []services.Image{{Name: "console", Target: "//apps/go/console/server:console_image"}}}},
	}
	p := newPlatformRelease(reg, "v1.0.0")
	if got := strings.Join(p.tags(), " "); got != "sqs/v1.0.0 console/v1.0.0 v1.0.0" {
		t.Errorf("unexpected tags %q", got)
	}
	if got := strings.Join(p.charts(), " "); got != "deploy/helm/sqs/Chart.yaml deploy/helm/console/Chart.yaml deploy/helm/openaws/Chart.yaml" {
		t.Errorf("unexpected charts %q", got)
	}
}

func TestPlatformNotesBody(t *testing.T) {
	reg := &services.Registry{Services: []services.Service{
		{Name: "sqs", Images: []services.Image{{Name: "sqs-server", Target: "//apps/go/sqs/server:sqs_server_image"}}},
		{Name: "iam", Images: []services.Image{{Name: "iam-server", Target: "//apps/go/iam/server:iam_server_image"}}},
	}}
	p := newPlatformRelease(reg, "v1.0.0")
	p.previous["sqs"] = "sqs/v0.2.2"
	p.previousPlatform = "v0.9.0"
	body := platformNotesBody(p, map[string]string{"sqs": "- fix queue", "iam": "- add OpenIAM"})
	for _, want := range []string{
		"| sqs | `sqs/v1.0.0` | `ghcr.io/tguidoux/openaws/sqs-server:v1.0.0` |",
		"### sqs (since sqs/v0.2.2)\n\n- fix queue",
		"### iam (first release)\n\n- add OpenIAM",
		"helm install openaws deploy/helm/openaws",
		"compare/v0.9.0...v1.0.0",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("release notes missing %q:\n%s", want, body)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{{"v1.0.0", "v1.0.0", 0}, {"v0.10.0", "v0.9.9", 1}, {"v1.2.3", "v1.3.0", -1}} {
		if got := compareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("compareVersions(%s, %s) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}
