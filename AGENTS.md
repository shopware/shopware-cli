# AGENTS.md

This file provides guidance to AI coding agents when working with code in this
repository, referred to as the "CLI" or "Shopware CLI".

Shopware CLI is a command line companion for common Shopware account, project,
and extension workflows.

## Development Commands

### Building and Running

- Prefer using `mise run [task]` if installed, otherwise:
  - **Build the CLI**: `go build -o ./bin/shopware-cli .`
  - **Run directly**: `go run main.go [command]`
  - **Run tests**: `go test ./...` or `go test ./[package_path]`
- `mise run test` runs the tests without network access (Linux and macOS only,
  use `mise run test-unit` elsewhere) and passes arguments through, e.g.
  `mise run test -- ./internal/verifier`
- `mise run check` runs format, build, test, vet and lint like CI, but not the
  `deployment`-tagged tests, the Agent Skills validation or the smoke tests
  that CI adds

### Code Quality

- **Use the modern standard library** like the `slices` and `maps` packages;
  the Go version is set in `go.mod`
- **Check Go modules**: `go mod tidy`
- **Format Go and Markdown**: `mise run format` (Go uses `golangci-lint fmt`,
  which CI checks; plain `go fmt` is not enough)
- **Lint**: `mise run lint` (golangci-lint including `go vet`, Markdown and the
  ast-grep project conventions), apply convention fixes with
  `mise run fix-conventions`
- **Introduce constants for values / strings used repeatedly**

## Architecture Overview

### Core Command Groups

1. **`account/`** - Shopware Account management (login, companies, extensions)
2. **`extension/`** - Extension development tools (build, validate, package)
3. **`project/`** - Shopware project management (creation, configuration,
   deployment)
4. **`ai/`** - Discover and install Shopware AI integrations (skills, MCP
   servers)

### Key Packages

- **`internal/extension/`** - Extension detection, config and asset building
- **`internal/shop/`** - Project config, Admin API client, project scaffolding
  and upgrade
- **`internal/verifier/`** - Code quality tools (PHPStan, ESLint, Twig linting),
  see `docs/adr/2026-10-22-unified-tool-results.md`
- **`internal/executor/`** - Runs console, Composer, PHP and npm commands in the
  project's environment (local, Docker or SSH)
- **`internal/docker/`** - Generates the Docker Compose setup for local project
  environments
- **`internal/proxy/`** - Local proxy to run many shops at once, see
  `docs/proxy.md`
- **`internal/tui/`** - Shared terminal UI components, see
  `internal/tui/README.md`
- **`internal/account-api/`** - Shopware Account API integration
- **`internal/system/`** - System utilities (PHP/Node detection, filesystem)
- **`internal/ai/`** - AI integrations (skills via skills.sh, MCP server
  configuration, AI client detection)
- **`internal/html/`** - Twig + HTML parsing and formatting
- **`internal/ci/`** - Log sections for GitHub Actions, GitLab CI and terminals
- **`logging/`** - zap logger carried in the context, use
  `logging.FromContext(ctx)`
- **`internal/deployment/`** - Defines backend capabilities and initialization
  inputs
  - **`internal/deployment/backend/`** - Selects an implementation from project
    configuration
  - **`internal/deployment/ssh/`** - Owns SSH transport, release layout, and
    multi-host coordination

The experimental `project deploy` commands require the `deployment` build tag
(for now), see `docs/deployment.md`. Without the tag, build, vet and lint skip
their files; prefix a task with `GOFLAGS=-tags=deployment` to include them, e.g.
`GOFLAGS=-tags=deployment mise run lint`.

### Shopware Extension System

The CLI detects three extension types in `internal/extension/root.go`: apps
(`manifest.xml`), platform plugins and bundles (both by the type in
`composer.json`). Each type has specific build, validation, and packaging rules.

### Configuration Files

- **User config** (`internal/userconfig`) - Optional preferences, loaded
  independently of the files below and never written by the CLI
- **Extension config** (schema in `internal/extension/config_schema.json`) -
  Exactly one of `.config/shopware-extension.yml`, `.shopware-extension.yml` or
  `.shopware-extension.yaml` is loaded
- **Project config** (schema in `internal/shop/config_schema.json`) - Exactly
  one of `.config/shopware-project.yml`, `.shopware-project.yml` or
  `.shopware-project.yaml` is loaded and deep-merged with its sibling `.local`
  override (e.g. `.config/shopware-project.local.yml`). Shop URL and Admin API
  credentials belong under `environments`; empty `-e` defaults to
  `environments.local`
- For both, the `.config/` file wins and is used for new projects; the
  root-level names are legacy and still supported, see
  `docs/adr/2026-08-18-project-config.md`

## Development Patterns

### Command Structure

Commands follow Cobra CLI patterns with:

- Main command in `cmd/[group]/[group].go`
- Subcommands in `cmd/[group]/[group]_[subcommand].go`, added to their parent
  from an `init` function
- Only `account` wires its dependencies through a `ServiceContainer`; the other
  groups create what they need directly

### Testing Strategy

- Unit tests alongside source files (`*_test.go`); what to test is covered by
  the "Tests" section of `docs/COMMAND_CONVENTIONS.md`
- Use testify for test assertions: `require` for preconditions that must hold
  for the test to continue, `assert` for the actual checks
- Build plugin, app and project fixtures with `internal/testhelper`; static
  test data belongs in `testdata/` directories
- Prefer assert.ElementsMatch on lists to ignore ordering issues

### Conventions

- Follow `docs/COMMAND_CONVENTIONS.md` for every command, flag, error and log
  message.
- Follow `docs/TELEMETRY.md` for implementing telemetry around newly implemented
  or existing features.
- Follow `docs/adr/2026-11-09-deprecation-policy.md` when renaming or removing
  commands, flags or config keys.
- Read the ADRs in `docs/adr/` that cover the area you change; `architecture.md`
  summarizes the current architecture and its direction.
- Use Conventional Commit titles such as `fix(project): …`; `CONTRIBUTING.md`
  defines the `deprecate:` and `remove:` prefixes. PR descriptions follow
  `.github/pull_request_template.md`, including before and after output for CLI
  or TUI changes.

### Documentation

- Developer docs for contributors to the CLI belong in this repo's `./docs`
  directory, either as an ADR (following `./docs/adr/YYYY-MM-DD-template.md`) or
  a dedicated Markdown file. Only important things should be documented here and
  not every small change. Ask if unsure.
- Agent Skills for CLI users live in `skills/` (see `docs/AGENT_SKILLS.md`).
  Review them for user-facing CLI changes and update them in the same PR when
  required.
- User docs for end-users of the CLI belong in a separate repository, found
  under <https://github.com/shopware/docs>
  - Suggest to update the docs based on the changes you made, when they are user
    facing
  - Ask for an existing local checkout of that docs repository or if you are
    allowed to clone it next to the current CLI repo
