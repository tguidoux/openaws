package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/tools/services"
)

// isTTY returns true if stdout is a terminal (not piped or redirected).
func isTTY() bool {
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// ─── ANSI Colors ────────────────────────────────────────────────────────────

var (
	colorReset  = ""
	colorRed    = ""
	colorGreen  = ""
	colorYellow = ""
	colorBlue   = ""
	colorBold   = ""
)

func initColors() {
	if isTTY() {
		colorReset = "\033[0m"
		colorRed = "\033[0;31m"
		colorGreen = "\033[0;32m"
		colorYellow = "\033[1;33m"
		colorBlue = "\033[0;34m"
		colorBold = "\033[1m"
	}
}

func info(format string, args ...any) {
	fmt.Printf("%sℹ️  %s%s\n", colorBlue, fmt.Sprintf(format, args...), colorReset)
}

func ok(format string, args ...any) {
	fmt.Printf("%s✅ %s%s\n", colorGreen, fmt.Sprintf(format, args...), colorReset)
}

func warn(format string, args ...any) {
	fmt.Printf("%s⚠️  %s%s\n", colorYellow, fmt.Sprintf(format, args...), colorReset)
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s❌ %s%s\n", colorRed, fmt.Sprintf(format, args...), colorReset)
	os.Exit(1)
}

// ─── Configuration ───────────────────────────────────────────────────────────

const (
	registry     = "ghcr.io/tguidoux/openaws"
	remoteName   = "origin"
	versionRegex = `^v[0-9]+\.[0-9]+\.[0-9]+$`
)

// releaseImage is an OCI image pushed on every release.
type releaseImage struct {
	repo   string
	target string
}

// release describes what is released for one service (derived from services.yaml).
type release struct {
	service   string
	tagPrefix string
	chartFile string
	chartDir  string
	images    []releaseImage
}

func newRelease(s services.Service) release {
	r := release{
		service:   s.Name,
		tagPrefix: s.TagPrefix(),
		chartDir:  s.ChartDir(),
		chartFile: filepath.Join(s.ChartDir(), "Chart.yaml"),
	}
	for _, img := range s.Images {
		r.images = append(r.images, releaseImage{repo: registry + "/" + img.Name, target: img.Target + "_push"})
	}
	return r
}

// tag returns the git tag for a version, e.g. "sqs/v1.2.3".
func (r release) tag(version string) string { return r.tagPrefix + version }

// ─── Flags ───────────────────────────────────────────────────────────────────

type flags struct {
	service     string
	version     string
	skipImage   bool
	skipTag     bool
	skipRelease bool
	dryRun      bool
	draft       bool
	preRelease  bool
	all         bool
	// printNotes has a --dry-run print the release notes it would publish.
	printNotes bool
}

func parseFlags(args []string) flags {
	f := flags{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--skip-image":
			f.skipImage = true
		case "--skip-tag":
			f.skipTag = true
		case "--skip-release":
			f.skipRelease = true
		case "--dry-run":
			f.dryRun = true
		case "--print-notes":
			f.printNotes = true
		case "--draft":
			f.draft = true
		case "--pre-release":
			f.preRelease = true
		case "--all":
			f.all = true
		case "--service":
			if i+1 >= len(args) {
				fail("--service requires a value")
			}
			i++
			f.service = args[i]
		case "-h", "--help":
			printUsage()
			os.Exit(0)
		default:
			// Accept both "v1.2.3" and "1.2.3" — normalize to "v1.2.3"
			normalized := arg
			if !strings.HasPrefix(normalized, "v") {
				normalized = "v" + normalized
			}
			if regexp.MustCompile(versionRegex).MatchString(normalized) {
				f.version = normalized
			} else {
				fail("Unknown argument: %s", arg)
			}
		}
	}
	return f
}

func printUsage() {
	fmt.Print(`Usage: release --service NAME [VERSION] [OPTIONS]
       release --all VERSION [OPTIONS]

Releases one openaws service (see services.yaml): bumps deploy/helm/NAME/Chart.yaml,
tags NAME/VERSION, pushes the service images and creates a GitHub Release.

With --all, releases every service and component of services.yaml at the same
VERSION: bumps every chart and the umbrella chart (deploy/helm/openaws) in one
commit, tags NAME/VERSION for each of them plus VERSION for the platform, pushes
every image (:VERSION and :latest) and creates one GitHub Release, VERSION, with
the changes of every service.

Arguments:
  VERSION                 Semantic version (e.g., v1.0.0). With --service it can be omitted to
                          auto-increment the patch of the latest NAME/v* tag; --all requires it.

Options:
  --service NAME          Service to release, e.g. ssm or sqs
  --all                   Release every service and component at VERSION
  --skip-image            Skip Bazel image build and push
  --skip-tag              Skip git tag creation and push
  --skip-release          Skip GitHub Release creation
  --dry-run               Show what would happen without making changes
  --print-notes          With --dry-run, also print the release notes (--all only)
  --draft                 Create the GitHub Release as a draft
  --pre-release           Mark the GitHub Release as a pre-release
  -h, --help              Show this help message

Examples:
  release --service sqs                       # Auto-increment: sqs/v0.1.0 → sqs/v0.1.1
  release --service sqs v1.0.0                # Release sqs/v1.0.0
  release --service ssm v2.0.0 --skip-image   # Tag ssm/v2.0.0, skip image push
  release --service sqs --dry-run             # Preview what would happen
  release --service sqs v0.9.0 --pre-release  # Create a pre-release
  release --all v0.4.0                        # Release everything as v0.4.0 (tags v0.4.0, sqs/v0.4.0, ...)
  release --all v0.4.0 --dry-run              # Preview a platform release
`)
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

func checkCommand(name string) {
	if _, err := exec.LookPath(name); err != nil {
		fail("Required command not found: %s", name)
	}
}

func runCommand(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Stderr = os.Stderr
	output, err := cmd.Output()
	return strings.TrimRight(string(output), "\n"), err
}

func runCommandInteractive(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func getRepoRoot() string {
	// Bazel sets BUILD_WORKSPACE_DIRECTORY when running via `bazel run`
	if wsDir := os.Getenv("BUILD_WORKSPACE_DIRECTORY"); wsDir != "" {
		return wsDir
	}
	// Fallback: use git to find the repo root
	output, err := runCommand("git", "rev-parse", "--show-toplevel")
	if err != nil {
		fail("Failed to find git repo root: %v", err)
	}
	return output
}

// latestVersion returns the highest released version of a service (e.g. "v1.2.3"
// for tag "sqs/v1.2.3"), falling back to the Helm chart version.
func latestVersion(r release) string {
	// Use --sort=-v:refname to get the highest semver tag, regardless of commit position
	output, err := runCommand("git", "tag", "--list", r.tagPrefix+"v*", "--sort=-v:refname")
	if v := versionFromTags(r, output); err == nil && v != "" {
		return v
	}

	// No git tags — fall back to Helm chart version
	chartVer := getChartVersion(r)
	if chartVer != "" {
		return "v" + chartVer
	}
	return "v0.1.0"
}

// versionFromTags returns the first valid version in a newline-separated tag list.
func versionFromTags(r release, tags string) string {
	for _, t := range strings.Split(tags, "\n") {
		v := strings.TrimPrefix(strings.TrimSpace(t), r.tagPrefix)
		if regexp.MustCompile(versionRegex).MatchString(v) {
			return v
		}
	}
	return ""
}

// previousVersionFromTags returns the newest valid version in a
// newline-separated tag list that is older than current ("" when there is
// none). A resumed release (--skip-tag) runs after its own tags exist, so the
// release being published must not count as the previous one: the notes
// would then cover no change at all.
func previousVersionFromTags(r release, tags, current string) string {
	for _, t := range strings.Split(tags, "\n") {
		v := strings.TrimPrefix(strings.TrimSpace(t), r.tagPrefix)
		if regexp.MustCompile(versionRegex).MatchString(v) && compareVersions(v, current) < 0 {
			return v
		}
	}
	return ""
}

func bumpPatchVersion(version string) string {
	stripped := strings.TrimPrefix(version, "v")
	parts := strings.Split(stripped, ".")
	if len(parts) != 3 {
		fail("Invalid version format: %s", version)
	}
	patch, err := strconv.Atoi(parts[2])
	if err != nil {
		fail("Invalid patch version in: %s", version)
	}
	patch++
	return fmt.Sprintf("v%s.%s.%d", parts[0], parts[1], patch)
}

func getChartVersion(r release) string {
	repoRoot := getRepoRoot()
	chartPath := filepath.Join(repoRoot, r.chartFile)

	file, err := os.Open(chartPath)
	if err != nil {
		return ""
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "version:") {
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				val := strings.TrimSpace(parts[1])
				val = strings.Trim(val, `"`)
				return val
			}
		}
	}
	return ""
}

func updateChartVersion(r release, version string, dryRun bool) {
	repoRoot := getRepoRoot()
	chartPath := filepath.Join(repoRoot, r.chartFile)
	stripped := strings.TrimPrefix(version, "v")

	if dryRun {
		info("[dry-run] Would update Chart.yaml: version=%s, appVersion=%s", stripped, version)
		return
	}

	content, err := os.ReadFile(chartPath)
	if err != nil {
		fail("Failed to read Chart.yaml: %v", err)
	}

	lines := strings.Split(string(content), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "version:") {
			lines[i] = fmt.Sprintf(`version: "%s"`, stripped)
		} else if strings.HasPrefix(line, "appVersion:") {
			lines[i] = fmt.Sprintf(`appVersion: "%s"`, version)
		}
	}

	output := strings.Join(lines, "\n")
	if err := os.WriteFile(chartPath, []byte(output), 0644); err != nil {
		fail("Failed to write Chart.yaml: %v", err)
	}

	ok("Updated Chart.yaml: version=%s, appVersion=%s", stripped, version)
}

func tagExists(tag string) bool {
	cmd := exec.Command("git", "rev-parse", tag)
	cmd.Stderr = nil
	cmd.Stdout = nil
	return cmd.Run() == nil
}

// preflight checks the tools and the working tree, and returns the current branch.
func preflight(f flags) string {
	checkCommand("git")
	checkCommand("bazel")
	if !f.skipRelease {
		checkCommand("gh")
	}

	// Check working tree is clean
	status, _ := runCommand("git", "status", "--porcelain")
	if status != "" {
		fail("Working tree is not clean. Please commit or stash changes before releasing.\n%s", status)
	}

	// Check we're on a branch
	currentBranch, _ := runCommand("git", "rev-parse", "--abbrev-ref", "HEAD")
	if currentBranch == "HEAD" {
		fail("Detached HEAD state. Please checkout a branch first.")
	}
	ok("On branch: %s", currentBranch)
	return currentBranch
}

// pushImages builds and pushes every image of a release as :version and :latest.
func pushImages(r release, version string, dryRun bool) {
	for _, img := range r.images {
		if dryRun {
			info("[dry-run] Would run: bazel run %s --stamp --embed_label=%s (and latest)", img.target, version)
			continue
		}
		for _, tag := range []string{version, "latest"} {
			info("Building and pushing OCI image to GHCR: %s:%s", img.repo, tag)
			if err := runCommandInteractive("bazel", "run", img.target, "--stamp", "--embed_label="+tag); err != nil {
				fail("Failed to push %s:%s: %v", img.repo, tag, err)
			}
			ok("Image pushed: %s:%s", img.repo, tag)
		}
	}
}

// serviceChanges lists the commits since previousTag that touch a service
// (its code and chart, plus the shared packages).
func serviceChanges(r release, previousTag string) string {
	paths := []string{"apps/go/" + r.service, "pkgs/v1/" + r.service, r.chartDir, "pkgs/v1/common", "pkgs/v1/server"}
	logArgs := []string{"log", "--pretty=format:- %s"}
	if previousTag != "" && tagExists(previousTag) {
		logArgs = append(logArgs, previousTag+"..HEAD")
	} else {
		logArgs = append(logArgs, "HEAD")
	}
	changes, _ := runCommand("git", append(append(logArgs, "--"), paths...)...)
	if changes == "" {
		changes = "- No changes since the previous release."
	}
	return changes
}

// createGitHubRelease creates the GitHub Release of an existing tag.
// latest=false keeps it from becoming the repository's "Latest" release.
func createGitHubRelease(tag, title, notes string, f flags, latest bool) {
	ghArgs := []string{"release", "create", tag, "--title", title, "--notes", notes, "--verify-tag"}
	if f.draft {
		ghArgs = append(ghArgs, "--draft")
	}
	if f.preRelease {
		ghArgs = append(ghArgs, "--prerelease")
	}
	if !latest {
		ghArgs = append(ghArgs, "--latest=false")
	}
	if err := runCommandInteractive("gh", ghArgs...); err != nil {
		fail("Failed to create GitHub Release %s: %v", tag, err)
	}
	ok("GitHub Release created: %s", tag)
}

// ─── Main ────────────────────────────────────────────────────────────────────

func main() {
	initColors()
	f := parseFlags(os.Args[1:])

	repoRoot := getRepoRoot()
	if err := os.Chdir(repoRoot); err != nil {
		fail("Failed to change to repo root: %v", err)
	}

	if f.service == "" && !f.all {
		printUsage()
		fail("--service or --all is required")
	}
	if f.service != "" && f.all {
		fail("--service and --all are mutually exclusive")
	}
	reg, err := services.Load(filepath.Join(repoRoot, services.RegistryFile))
	if err != nil {
		fail("%v", err)
	}
	if f.all {
		releaseAll(reg, f)
		return
	}
	svc, err := reg.Get(f.service)
	if err != nil {
		fail("%v", err)
	}
	rel := newRelease(svc)
	info("Releasing service: %s%s%s", colorBold, rel.service, colorReset)

	// ─── Preflight Checks ───────────────────────────────────────────────────
	info("Running preflight checks...")

	currentBranch := preflight(f)

	// ─── Determine Version ──────────────────────────────────────────────────
	// Capture the previous tag BEFORE creating the new one, so release notes
	// cover the correct commit range.
	previousVersion := latestVersion(rel)
	previousTag := rel.tag(previousVersion)

	if f.version == "" {
		f.version = bumpPatchVersion(previousVersion)
		info("No version specified. Auto-incrementing: %s → %s", previousTag, rel.tag(f.version))
	} else {
		info("Using specified version: %s", f.version)
	}

	// Validate version format
	if !regexp.MustCompile(versionRegex).MatchString(f.version) {
		fail("Invalid version format. Expected: v1.2.3 (semver with 'v' prefix)")
	}

	tag := rel.tag(f.version)

	// Check if tag already exists. With --skip-tag an existing tag is allowed,
	// so a release interrupted after tagging (e.g. a failed image push) can be
	// resumed: release --service X vX.Y.Z --skip-tag
	if tagExists(tag) && !f.skipTag {
		fail("Tag %s already exists! (use --skip-tag to resume an interrupted release)", tag)
	}

	strippedVersion := strings.TrimPrefix(f.version, "v")
	info("Release version: %s%s%s", colorBold, f.version, colorReset)

	// ─── Step 1: Update Helm Chart ──────────────────────────────────────────
	fmt.Println()
	info("%sStep 1: Update Helm Chart%s", colorBold, colorReset)

	currentChartVersion := getChartVersion(rel)
	info("Current %s: version=%s", rel.chartFile, currentChartVersion)

	updateChartVersion(rel, f.version, f.dryRun)

	if !f.dryRun {
		if _, err := runCommand("git", "add", rel.chartFile); err != nil {
			fail("Failed to stage Chart.yaml: %v", err)
		}
	}

	// ─── Step 2: Commit Version Bump ────────────────────────────────────────
	fmt.Println()
	info("%sStep 2: Commit version bump%s", colorBold, colorReset)

	commitMsg := fmt.Sprintf("release(%s): bump %s Helm chart to %s", tag, rel.service, strippedVersion)
	if f.dryRun {
		info("[dry-run] Would commit: %s", commitMsg)
	} else if exec.Command("git", "diff", "--cached", "--quiet").Run() == nil {
		info("Chart.yaml already at %s, nothing to commit", strippedVersion)
	} else {
		if _, err := runCommand("git", "commit", "-m", commitMsg); err != nil {
			fail("Failed to commit version bump: %v", err)
		}
		ok("Committed version bump")
	}

	// ─── Step 3: Create and Push Git Tag ────────────────────────────────────
	fmt.Println()
	info("%sStep 3: Create and push git tag%s", colorBold, colorReset)

	if f.skipTag {
		warn("Skipping git tag creation (--skip-tag)")
	} else {
		if f.dryRun {
			info("[dry-run] Would create annotated tag: %s", tag)
			info("[dry-run] Would push tag %s to %s", tag, remoteName)
		} else {
			if _, err := runCommand("git", "tag", "-a", tag, "-m", "Release "+tag); err != nil {
				fail("Failed to create tag: %v", err)
			}
			ok("Created annotated tag: %s", tag)

			if err := runCommandInteractive("git", "push", remoteName, tag); err != nil {
				fail("Failed to push tag: %v", err)
			}
			ok("Pushed tag %s to %s", tag, remoteName)
		}
	}

	// Publish the version bump commit (through a pull request when the branch
	// is protected). The tag already points at it.
	if !f.dryRun {
		pushVersionBump(currentBranch, tag, commitMsg)
	}

	// ─── Step 4: Build and Push OCI Image ────────────────────────────────────
	fmt.Println()
	info("%sStep 4: Build and push OCI image%s", colorBold, colorReset)

	if f.skipImage {
		warn("Skipping image build and push (--skip-image)")
	} else {
		pushImages(rel, f.version, f.dryRun)
	}

	// ─── Step 5: Create GitHub Release ──────────────────────────────────────
	fmt.Println()
	info("%sStep 5: Create GitHub Release%s", colorBold, colorReset)

	if f.skipRelease {
		warn("Skipping GitHub Release creation (--skip-release)")
	} else {
		if f.dryRun {
			info("[dry-run] Would create GitHub Release: %s", tag)
			if f.draft {
				info("[dry-run] Release would be created as a draft")
			}
			if f.preRelease {
				info("[dry-run] Release would be marked as pre-release")
			}
		} else {
			// previousTag was captured before the new tag was created.
			notes := releaseNotesBody(rel, f.version, serviceChanges(rel, previousTag))
			createGitHubRelease(tag, fmt.Sprintf("%s %s", rel.service, f.version), notes, f, true)
		}
	}

	// ─── Summary ─────────────────────────────────────────────────────────────
	fmt.Println()
	fmt.Printf("%s%s════════════════════════════════════════════════════%s\n", colorGreen, colorBold, colorReset)
	fmt.Printf("%s%s  🎉 Release %s completed successfully!%s\n", colorGreen, colorBold, tag, colorReset)
	fmt.Printf("%s%s════════════════════════════════════════════════════%s\n", colorGreen, colorBold, colorReset)
	fmt.Println()
	fmt.Printf("  %sGit Tag:%s        %s\n", colorBold, colorReset, tag)
	for _, img := range rel.images {
		fmt.Printf("  %sImage:%s          %s:%s (and :latest)\n", colorBold, colorReset, img.repo, f.version)
	}
	fmt.Printf("  %sHelm:%s           helm install %s %s --set image.tag=%s\n", colorBold, colorReset, rel.service, rel.chartDir, f.version)
	fmt.Println()
}

// releaseNotesBody renders the GitHub Release body for a service release.
func releaseNotesBody(r release, version, changes string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Changes\n\n%s\n\n## Docker Images\n\n```\n", changes)
	for _, img := range r.images {
		fmt.Fprintf(&b, "docker pull %s:%s\n", img.repo, version)
	}
	fmt.Fprintf(&b, "```\n\n## Helm\n\n```bash\nhelm dependency build %s\nhelm install %s %s \\\n  --set image.tag=%s \\\n  --set secret.serverSecret=$(openssl rand -hex 32)\n```\n",
		r.chartDir, r.service, r.chartDir, version)
	return b.String()
}

// pushVersionBump publishes the version bump commit on branch. When the branch
// is protected (changes must go through a pull request), it pushes the commit to
// a release branch, opens a pull request and merges it. The tags already point
// at the commit, so a failure here only leaves the charts on branch behind.
func pushVersionBump(branch, tag, commitMsg string) {
	ahead, err := runCommand("git", "rev-list", "--count", remoteName+"/"+branch+"..HEAD")
	if err == nil && ahead == "0" {
		info("%s/%s already has the version bump", remoteName, branch)
		return
	}
	if err := runCommandInteractive("git", "push", remoteName, "HEAD:refs/heads/"+branch); err == nil {
		ok("Pushed commits to %s/%s", remoteName, branch)
		return
	}
	warn("Could not push to %s/%s directly (protected branch?), opening a pull request", remoteName, branch)

	if _, err := exec.LookPath("gh"); err != nil {
		warn("gh not found: open a PR to update the charts on %s from tag %s.", branch, tag)
		return
	}
	prBranch := "release/" + tag
	if err := runCommandInteractive("git", "push", "--force", remoteName, "HEAD:refs/heads/"+prBranch); err != nil {
		warn("Could not push %s: %v; open a PR to update the charts on %s from tag %s.", prBranch, err, branch, tag)
		return
	}
	body := fmt.Sprintf("Version bump of the Helm charts for release `%s`, opened by the release tool because `%s` is protected.", tag, branch)
	if err := runCommandInteractive("gh", "pr", "create", "--base", branch, "--head", prBranch, "--title", commitMsg, "--body", body); err != nil {
		warn("Could not open the pull request for %s: %v", prBranch, err)
		return
	}
	if err := runCommandInteractive("gh", "pr", "merge", prBranch, "--rebase", "--delete-branch"); err != nil {
		warn("Could not merge the pull request for %s: %v; merge it by hand.", prBranch, err)
		return
	}
	ok("Merged the version bump into %s/%s", remoteName, branch)
}
