# Contributing to openaws

First off, thank you for considering contributing to openaws! 🎉

This document describes how to set up your development environment and submit changes.

## Table of Contents

- [Code of Conduct](#code-of-conduct)
- [Prerequisites](#prerequisites)
- [Development Setup](#development-setup)
- [Project Structure](#project-structure)
- [Build System (Bazel)](#build-system-bazel)
- [Coding Conventions](#coding-conventions)
- [Testing](#testing)
- [Submitting Changes](#submitting-changes)
- [Adding a New Service](#adding-a-new-service)
- [Reporting Bugs](#reporting-bugs)
- [Feature Requests](#feature-requests)

## Code of Conduct

This project follows the [Contributor Covenant Code of Conduct](CODE_OF_CONDUCT.md). By participating, you are expected to uphold this code.

## Prerequisites

| Tool | Version | Install |
|------|---------|---------|
| [Go](https://go.dev/dl/) | 1.25+ | `brew install go` |
| [Bazelisk](https://github.com/bazelbuild/bazelisk) | Latest | `brew install bazelisk` |
| [Git](https://git-scm.com/) | 2.20+ | `brew install git` |

Bazelisk manages the Bazel version automatically — you don't need to install Bazel directly.

## Development Setup

```bash
# Clone your fork
git clone https://github.com/<your-username>/openaws.git
cd openaws

# Add upstream remote
git remote add upstream https://github.com/tguidoux/openaws.git

# Initialize the workspace (formats Bazel files, regenerates BUILD files)
bazel run //:clean

# Verify everything builds and tests pass
bazel test //...
```

## Project Structure

```
openaws/
├── apps/go/server/    # openaws-server (SSM API, agent API, session relay, UI)
├── apps/go/agent/     # openaws-agent binary
├── pkgs/v1/           # Shared libraries (config, logger, kv, ssm domain services, agent, ssmmessages)
├── tools/             # Custom Bazel rules and dev tooling
├── deploy/helm/       # Helm charts: openaws-common library, per-service charts, openaws umbrella
├── examples/          # Docker, Compose, Kubernetes and AWS CLI examples
├── docs/              # Documentation
└── .github/           # CI workflows, issue/PR templates
```

See [docs/architecture.md](docs/architecture.md) for the full architecture overview.

## Build System (Bazel)

openaws uses Bazel with custom `openaws_go_*` rules for hermetic, reproducible builds.

### Common Commands

```bash
# Full workspace cleanup (format + regenerate)
bazel run //:clean

# Go-specific: update BUILD files and dependencies
bazel run //:go.clean

# Bazel file formatting
bazel run //:bazel.clean

# Regenerate BUILD files after adding Go files or packages
bazel run //:gazelle

# Build everything
bazel build //apps/go/...

# Run all tests
bazel test //...

# Run the server
bazel run //apps/go/server:openaws-server

# Build and load Docker image
bazel run //apps/go/server:openaws_server_image_platform_transition_load_docker
```

### Adding Go Dependencies

1. Add the import to your Go code
2. Add the dependency to `go.mod`
3. Run `bazel run //:go.clean`
4. Follow any buildozer command prompts to update BUILD files

### Custom Bazel Rules

We use custom macros instead of standard `go_*` rules:

| Custom Rule | Replaces |
|-------------|----------|
| `openaws_go_library` | `go_library` |
| `openaws_go_binary` | `go_binary` |
| `openaws_go_test` | `go_test` |
| `openaws_go_image` | `go_image` |

After adding new Go files or packages, always run `bazel run //:gazelle` to auto-generate BUILD.bazel entries.

## Coding Conventions

### Go Style

- Follow [Effective Go](https://go.dev/doc/effective_go) and the [Go Code Review Comments](https://github.com/golang/go/wiki/CodeReviewComments)
- Use `gofmt` / `goimports` for formatting (run via `bazel run //:bazel.clean`)
- Static analysis is enforced via [Bazel nogo](https://github.com/bazelbuild/rules_go/blob/master/docs/go/core.rst#nogo) — configured in `nogo_config.json` at the repo root. It runs automatically on every `bazel build` / `bazel test`, so no separate lint command is needed
- Prefer simple, readable code over clever solutions
- Keep functions small and focused on a single responsibility
- Use clear, descriptive variable and function names
- Prefer early returns and guard clauses over deep nesting

### Error Handling

- Handle errors explicitly — never ignore them
- Provide meaningful error messages with context
- Use `fmt.Errorf("doing X: %w", err)` for wrapping
- Fail fast and fail clearly — don't continue with invalid state

### Logging

- Use structured logging via the `pkgs/v1/logger/` package
- Include context (request IDs, parameter names, instance/command/session IDs) in log entries
- Never log sensitive data (secrets, SecureString values, tokens, command output in production)

### Configuration

- Configuration structs embed `config.ConfigI[T]` for automatic loading and validation
- Use YAML tags for all config fields
- Never hardcode secrets — reference AWS SSM Parameter Store paths in production configs

### Visibility

- Use `//visibility:public` for shared libraries in `pkgs/v1/`
- Use `//visibility:private` for internal packages

## Testing

### Test Conventions

- Test files go in a `tests/` subfolder within each package:
  ```
  pkgs/v1/mypackage/
  ├── BUILD.bazel          # Library definitions only
  ├── mycode.go
  └── tests/
      ├── BUILD.bazel      # Test definitions
      └── mycode_test.go   # Go tests
  ```
- Use `testify/assert` for assertions
- Test the happy path, error cases, and edge conditions
- Make tests independent — they should not rely on each other
- Use descriptive test names that explain what is being tested

### Running Tests

```bash
# Run all tests
bazel test //...

# Run specific package tests
bazel test //pkgs/v1/ssm/parameters/tests:go_default_test
bazel test //apps/go/server/handlers/tests:go_default_test

# Run with verbose output
bazel test --test_output=all //pkgs/v1/ssm/parameters/tests:go_default_test
```

After adding new test files, run `bazel run //:gazelle` to generate BUILD.bazel entries.

## Submitting Changes

### Branch Protection

The `main` branch is protected. All changes must go through a pull request — direct pushes are not allowed. PRs require:

- At least one review approval
- All CI checks passing
- Branch must be up to date with `main` before merging

### Pull Request Process

1. **Fork** the repository and create a feature branch from `main`:
   ```bash
   git checkout -b my-feature
   ```
2. **Make** your changes, following the coding conventions above
3. **Test** your changes:
   ```bash
   bazel run //:clean    # Clean workspace
   bazel test //...       # Run all tests
   ```
4. **Commit** with a clear, descriptive message:
   ```bash
   git commit -m "Add support for FIFO message group deduplication"
   ```
   - Use the imperative mood ("Add" not "Added")
   - Reference issues: `Fixes #123` or `Refs #123`
5. **Push** to your fork:
   ```bash
   git push origin my-feature
   ```
6. **Open a Pull Request** against the `main` branch
   - Fill in the PR template completely
   - Link related issues
   - Ensure CI passes

### PR Checklist

Before submitting your PR, verify:

- [ ] Code follows the project's coding conventions
- [ ] Tests are added for new functionality
- [ ] All tests pass: `bazel test //...`
- [ ] BUILD.bazel files are updated: `bazel run //:gazelle`
- [ ] Bazel files are formatted: `bazel run //:bazel.clean`
- [ ] No secrets or credentials are committed
- [ ] Documentation is updated if needed
- [ ] Commit messages are clear and descriptive

### Commit Message Guidelines

- Use the imperative mood: "Add" not "Added", "Fix" not "Fixed"
- Keep the subject line under 72 characters
- Reference issues when applicable: `Fixes #123`
- For breaking changes, start with `BREAKING CHANGE:`

## Releasing

There are two ways to release:

- **Everything at once** (recommended): every service and component at the same version, `vX.Y.Z`.
- **One service**: a single service at its own version, `<service>/vX.Y.Z`.

### Who can release

Only the repository owner (`tguidoux`) can release:

- both release workflows run only when `tguidoux` starts them, on `main`, in the `tguidoux/openaws` repository;
  for anyone else, or on any other branch, every job is skipped;
- the jobs that publish run in the `release` GitHub environment. It only accepts `main`, requires `tguidoux` to
  approve each run, and admins cannot bypass it. Pushing tags and images also needs write access to the
  repository, which only the owner has.

### Releasing everything

Run the **Release all** GitHub Actions workflow (Actions → Release all → Run workflow, on `main`) with a version such as
`v0.4.0`, then approve the `release` environment when the run asks for it.
The workflow first verifies the repository: version format, the services check, `bazel test //...` and the Helm tests.
It then runs `bazel run //tools/release -- --all v0.4.0`, which:

1. bumps every chart of `services.yaml` (services and components) and the umbrella chart `deploy/helm/openaws` to
   `0.4.0` (`appVersion: v0.4.0`), refreshes `deploy/helm/openaws/Chart.lock`, and commits;
2. creates the tags `<service>/v0.4.0` for every service and component, plus the platform tag `v0.4.0`, and pushes
   them in one atomic push;
3. builds and pushes every image as `:v0.4.0` and `:latest`;
4. creates the GitHub Release `v0.4.0` with an image table, Helm instructions, and the changes of every service since
   its previous tag.

Workflow inputs: `dry-run` (preview only), `draft`, `pre-release`, and `resume`. `resume` re-runs a release whose tags
were already pushed, for example after a failed image push, without tagging again. Locally:

```bash
bazel run //tools/release -- --all v0.4.0 --dry-run   # preview
bazel run //tools/release -- --all v0.4.0 --dry-run --print-notes  # preview, with the release notes
bazel run //tools/release -- --all v0.4.0             # release
bazel run //tools/release -- --all v0.4.0 --skip-tag  # resume an interrupted release
```

The release job runs in the `release` environment, which waits for the owner's approval before anything is
published. A run that stays *waiting* after its tests pass is waiting for that approval.

### Releasing one service

The release tool at [`tools/release`](tools/release/main.go) reads
[`services.yaml`](services.yaml) and handles the whole flow for one service: Helm chart version bump, a git tag
`<service>/vX.Y.Z`, building and pushing the multi-arch OCI images with Bazel, and creating the GitHub Release.

### Creating a Release

```bash
# Auto-increment the patch version from the latest sqs/v* tag (e.g. sqs/v0.1.0 → sqs/v0.1.1)
bazel run //tools/release:release -- --service sqs

# Release a specific version
bazel run //tools/release:release -- --service ssm v1.0.0

# Preview what would happen (no changes made)
bazel run //tools/release:release -- --service sqs --dry-run

# Create a pre-release, or skip specific steps
bazel run //tools/release:release -- --service sqs v0.9.0 --pre-release
bazel run //tools/release:release -- --service sqs v1.0.0 --skip-image --skip-release
```

You can also run a single-service release from the **Release (single service)** GitHub Actions workflow (manual dispatch). It takes the service, version,
draft, pre-release and skip flags as inputs.

### Release Process

1. The tool updates `deploy/helm/<service>/Chart.yaml` (`version` and `appVersion`).
2. It commits the version bump.
3. It creates the annotated git tag `<service>/vX.Y.Z` and pushes it.
4. It builds and pushes every image listed for the service in `services.yaml` (`bazel run <target>_push --stamp`),
   for example `ghcr.io/tguidoux/openaws/sqs-server`.
5. It creates a GitHub Release with notes built from the commits that touched the service or shared code since the
   previous tag.

### Updating the Changelog

After a release, update [`CHANGELOG.md`](CHANGELOG.md) with the changes for the new version, following the [Keep a Changelog](https://keepachangelog.com/) format.

## Adding a New Service

Every openaws service follows the same conventions (layout, ports, Helm chart, registry), verified by
`bazel run //tools/services:check`. Generate everything — server skeleton, domain package stub, Helm chart,
docs, examples and all the registry entries — with the scaffold:

```bash
bazel run //tools/scaffold -- new <name> --title "OpenXYZ" --aws "AWS <Service>"
bazel run //:gazelle     # generate the BUILD.bazel entries
```

Then implement the real actions on top of the skeleton. The full walkthrough (flags, what gets
generated, implementing actions, releasing) lives in
[docs/adding-a-service.md](docs/adding-a-service.md).

## Reporting Bugs

Bugs are tracked as [GitHub Issues](https://github.com/tguidoux/openaws/issues). Use the **Bug Report** template and include:

- A clear, descriptive title
- Steps to reproduce the issue
- Expected vs. actual behavior
- Your environment (OS, Go version, openaws version)
- Relevant logs or error messages

## Feature Requests

Feature requests are also tracked as [GitHub Issues](https://github.com/tguidoux/openaws/issues). Use the **Feature Request** template and include:

- A clear description of the proposed feature
- The use case or problem it solves
- Any alternatives you've considered
- Whether you're willing to help implement it

## Questions

For questions about using openaws, please [open a discussion](https://github.com/tguidoux/openaws/discussions) rather than an issue.

---

Thank you for contributing to openaws! 🚀
