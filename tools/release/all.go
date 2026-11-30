package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/tools/services"
)

// umbrellaChartDir is the chart installing every service and component.
const umbrellaChartDir = "deploy/helm/openaws"

// platformRelease is a release of every service and component at one version.
type platformRelease struct {
	version  string
	units    []release
	previous map[string]string // unit -> previous tag ("" when none)
	// previousPlatform is the previous platform tag (e.g. "v0.3.0"), "" when none.
	previousPlatform string
}

// tags returns every tag of the release: one per unit, then the platform tag.
func (p platformRelease) tags() []string {
	out := make([]string, 0, len(p.units)+1)
	for _, u := range p.units {
		out = append(out, u.tag(p.version))
	}
	return append(out, p.version)
}

// charts returns every Chart.yaml bumped by the release (units, then the umbrella chart).
func (p platformRelease) charts() []string {
	out := make([]string, 0, len(p.units)+1)
	for _, u := range p.units {
		out = append(out, u.chartFile)
	}
	return append(out, filepath.Join(umbrellaChartDir, "Chart.yaml"))
}

func newPlatformRelease(reg *services.Registry, version string) platformRelease {
	p := platformRelease{version: version, previous: map[string]string{}}
	for _, s := range reg.Releasables() {
		p.units = append(p.units, newRelease(s))
	}
	return p
}

// releaseAll releases every service and component of services.yaml at f.version.
func releaseAll(reg *services.Registry, f flags) {
	if f.version == "" {
		fail("--all requires a VERSION (e.g. release --all v1.0.0)")
	}
	p := newPlatformRelease(reg, f.version)
	names := make([]string, 0, len(p.units))
	for _, u := range p.units {
		names = append(names, u.service)
	}
	info("Releasing every service and component as %s%s%s: %s", colorBold, f.version, colorReset, strings.Join(names, ", "))

	info("Running preflight checks...")
	currentBranch := preflight(f)
	if !f.dryRun {
		checkCommand("helm")
	}

	// Previous tags are captured before tagging, so release notes cover the right range.
	for _, u := range p.units {
		if out, err := runCommand("git", "tag", "--list", u.tagPrefix+"v*", "--sort=-v:refname"); err == nil {
			if v := versionFromTags(u, out); v != "" {
				p.previous[u.service] = u.tag(v)
				if compareVersions(v, f.version) > 0 {
					warn("%s is already at %s, newer than %s", u.service, v, f.version)
				}
			}
		}
	}
	if out, err := runCommand("git", "tag", "--list", "v*", "--sort=-v:refname"); err == nil {
		p.previousPlatform = versionFromTags(release{}, out)
	}

	// With --skip-tag existing tags are allowed, so an interrupted release
	// (e.g. a failed image push) can be resumed.
	if !f.skipTag {
		var existing []string
		for _, t := range p.tags() {
			if tagExists(t) {
				existing = append(existing, t)
			}
		}
		if len(existing) > 0 {
			fail("Tags already exist: %s (use --skip-tag to resume an interrupted release)", strings.Join(existing, ", "))
		}
	}

	// ─── Step 1: Bump every Helm chart ───────────────────────────────────────
	fmt.Println()
	info("%sStep 1: Update Helm charts%s", colorBold, colorReset)
	for _, u := range p.units {
		updateChartVersion(u, f.version, f.dryRun)
	}
	updateChartVersion(release{chartFile: filepath.Join(umbrellaChartDir, "Chart.yaml")}, f.version, f.dryRun)
	if f.dryRun {
		info("[dry-run] Would refresh %s/Chart.lock (helm dependency update)", umbrellaChartDir)
	} else {
		// The umbrella lock records the chart versions: refresh it or
		// `helm dependency build` fails on the new versions.
		if err := runCommandInteractive("helm", "dependency", "update", umbrellaChartDir, "--skip-refresh"); err != nil {
			fail("Failed to refresh %s/Chart.lock: %v", umbrellaChartDir, err)
		}
		args := append([]string{"add", filepath.Join(umbrellaChartDir, "Chart.lock")}, p.charts()...)
		if _, err := runCommand("git", args...); err != nil {
			fail("Failed to stage charts: %v", err)
		}
	}

	// ─── Step 2: Commit the version bump ────────────────────────────────────
	fmt.Println()
	info("%sStep 2: Commit version bump%s", colorBold, colorReset)
	stripped := strings.TrimPrefix(f.version, "v")
	commitMsg := fmt.Sprintf("release(%s): bump every Helm chart to %s", f.version, stripped)
	switch {
	case f.dryRun:
		info("[dry-run] Would commit: %s", commitMsg)
	case exec.Command("git", "diff", "--cached", "--quiet").Run() == nil:
		info("Charts already at %s, nothing to commit", stripped)
	default:
		if _, err := runCommand("git", "commit", "-m", commitMsg); err != nil {
			fail("Failed to commit version bump: %v", err)
		}
		ok("Committed version bump")
	}

	// ─── Step 3: Tag ─────────────────────────────────────────────────────────
	fmt.Println()
	info("%sStep 3: Create and push git tags%s", colorBold, colorReset)
	switch {
	case f.skipTag:
		warn("Skipping git tag creation (--skip-tag)")
	case f.dryRun:
		info("[dry-run] Would create and push annotated tags: %s", strings.Join(p.tags(), ", "))
	default:
		for _, t := range p.tags() {
			if _, err := runCommand("git", "tag", "-a", t, "-m", "Release "+t); err != nil {
				fail("Failed to create tag %s: %v", t, err)
			}
		}
		ok("Created tags: %s", strings.Join(p.tags(), ", "))
		// One push, so either every tag lands or none does.
		if err := runCommandInteractive("git", append([]string{"push", "--atomic", remoteName}, p.tags()...)...); err != nil {
			fail("Failed to push tags: %v", err)
		}
		ok("Pushed tags to %s", remoteName)
	}
	if !f.dryRun {
		if err := runCommandInteractive("git", "push", remoteName, currentBranch); err != nil {
			warn("Could not push the version bump to %s/%s (protected branch?): %v", remoteName, currentBranch, err)
			warn("The tags contain the bump; open a PR to update the charts on %s.", currentBranch)
		} else {
			ok("Pushed commits to %s/%s", remoteName, currentBranch)
		}
	}

	// ─── Step 4: Images ──────────────────────────────────────────────────────
	fmt.Println()
	info("%sStep 4: Build and push OCI images%s", colorBold, colorReset)
	if f.skipImage {
		warn("Skipping image build and push (--skip-image)")
	} else {
		for _, u := range p.units {
			pushImages(u, f.version, f.dryRun)
		}
	}

	// ─── Step 5: GitHub Release ──────────────────────────────────────────────
	fmt.Println()
	info("%sStep 5: Create GitHub Release%s", colorBold, colorReset)
	switch {
	case f.skipRelease:
		warn("Skipping GitHub Release creation (--skip-release)")
	case f.dryRun:
		info("[dry-run] Would create GitHub Release %s (openaws %s)", f.version, f.version)
	case releaseExists(f.version):
		warn("GitHub Release %s already exists, leaving it as is", f.version)
	default:
		changes := map[string]string{}
		for _, u := range p.units {
			changes[u.service] = serviceChanges(u, p.previous[u.service])
		}
		createGitHubRelease(f.version, "openaws "+f.version, platformNotesBody(p, changes), f, true)
	}

	fmt.Println()
	fmt.Printf("%s%s════════════════════════════════════════════════════%s\n", colorGreen, colorBold, colorReset)
	fmt.Printf("%s%s  🎉 Release openaws %s completed successfully!%s\n", colorGreen, colorBold, f.version, colorReset)
	fmt.Printf("%s%s════════════════════════════════════════════════════%s\n", colorGreen, colorBold, colorReset)
	fmt.Println()
	fmt.Printf("  %sGit tags:%s       %s\n", colorBold, colorReset, strings.Join(p.tags(), " "))
	for _, u := range p.units {
		for _, img := range u.images {
			fmt.Printf("  %sImage:%s          %s:%s (and :latest)\n", colorBold, colorReset, img.repo, f.version)
		}
	}
	fmt.Printf("  %sHelm:%s           helm install openaws %s --set <svc>.enabled=true\n", colorBold, colorReset, umbrellaChartDir)
	fmt.Println()
}

// releaseExists reports whether a GitHub Release exists for tag.
func releaseExists(tag string) bool {
	cmd := exec.Command("gh", "release", "view", tag)
	cmd.Stdout, cmd.Stderr = nil, nil
	return cmd.Run() == nil
}

// platformNotesBody renders the GitHub Release body of a platform release.
func platformNotesBody(p platformRelease, changes map[string]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Every openaws service and component, released together as **%s**.\n\n", p.version)
	b.WriteString("| Component | Tag | Images |\n|-----------|-----|--------|\n")
	for _, u := range p.units {
		var imgs []string
		for _, img := range u.images {
			imgs = append(imgs, fmt.Sprintf("`%s:%s`", img.repo, p.version))
		}
		fmt.Fprintf(&b, "| %s | `%s` | %s |\n", u.service, u.tag(p.version), strings.Join(imgs, "<br>"))
	}
	fmt.Fprintf(&b, "\n## Helm\n\n```bash\nhelm dependency build %s\nhelm install openaws %s \\\n  --set sqs.enabled=true --set sqs.secret.serverSecret=$(openssl rand -hex 32)\n```\n",
		umbrellaChartDir, umbrellaChartDir)
	b.WriteString("\n## Changes\n")
	for _, u := range p.units {
		since := "first release"
		if prev := p.previous[u.service]; prev != "" {
			since = "since " + prev
		}
		fmt.Fprintf(&b, "\n### %s (%s)\n\n%s\n", u.service, since, changes[u.service])
	}
	if p.previousPlatform != "" {
		fmt.Fprintf(&b, "\n**Full changelog**: https://github.com/tguidoux/openaws/compare/%s...%s\n", p.previousPlatform, p.version)
	}
	return b.String()
}

// compareVersions compares two vX.Y.Z versions (-1, 0 or 1).
func compareVersions(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	for i := range pa {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func versionParts(v string) [3]int {
	var out [3]int
	if !regexp.MustCompile(versionRegex).MatchString(v) {
		return out
	}
	for i, s := range strings.Split(strings.TrimPrefix(v, "v"), ".") {
		out[i], _ = strconv.Atoi(s)
	}
	return out
}
