# AGENTS.md

Shopware CLI is a command line companion for common Shopware account, project,
and extension workflows.

## Contributing

These rules apply whether or not a contributor skill is loaded:

- Follow [CONTRIBUTING.md](CONTRIBUTING.md). New features, commands, flags, or
  changes to output or behaviour need an issue first, ideally with a
  maintainer's go-ahead; small fixes can go straight to a pull request. Skip
  this when the work is already agreed: a linked issue a maintainer agreed to,
  write access to the repository, or the user says so.
- User guides on developer.shopware.com live in shopware/docs: a change that
  needs one gets a second pull request there. Ask a maintainer before adding a
  page to `docs/`.
- Before handing work back, run `mise run check`. Without mise, `go test ./...`
  and `golangci-lint run ./...` skip the Markdown, conventions and workflow
  lints and the lint-rule tests: name them as not run in the PR. Never report a
  check as passed that did not run.
- Write pull request descriptions with `.github/pull_request_template.md`.

| Task                                                                 | Skill                        |
| -------------------------------------------------------------------- | ---------------------------- |
| Discuss an idea, set up, fork and branch                             | `shopware-contribute-start`  |
| Write a bug report, feature request or PR description; answer review | `shopware-contribute-submit` |
| Choose local checks; understand a failing CI check                   | `shopware-contribute-verify` |

Read the skill from `skills/<name>/SKILL.md` in this repository.

## Development Commands

### Building and Running

- Prefer using `mise run [task]` if installed, otherwise:
  - **Build the CLI**: `go build -o ./bin/shopware-cli .`
  - **Run directly**: `go run main.go [command]`
  - **Run tests**: `go test ./...` or `go test ./[package_path]`
- `mise run test` runs the tests without network access (Linux and macOS only,
  use `mise run test-unit` elsewhere) and passes arguments through, e.g.
  `mise run test -- ./internal/verifier`; use `httptest` servers instead of real
  endpoints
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

The command groups (`account`, `ai`, `extension`, `project`) are registered in
`cmd/root.go`; `architecture.md` summarizes the architecture and its extension
points.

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
- **`logging/`** - zap logger carried in the context, use
  `logging.FromContext(ctx)`
- **`internal/deployment/`** - Deployment backends, see `docs/deployment.md`

The experimental `project deploy` commands require the `deployment` build tag
(for now), see `docs/deployment.md`. Without the tag, build, vet and lint skip
their files; prefix a task with `GOFLAGS=-tags=deployment` to include them, e.g.
`GOFLAGS=-tags=deployment mise run lint`.

### Configuration Files

- **User config** (`internal/userconfig`) - Optional preferences, loaded
  independently of the files below and never written by the CLI
- **Extension config** (schema in `internal/extension/config_schema.json`) -
  Exactly one of `.config/shopware-extension.yml`, `.shopware-extension.yml` or
  `.shopware-extension.yaml` is loaded
- **Project config** (schema in `internal/shop/config_schema.json`) - An
  explicit `--project-config` path always wins; otherwise exactly one of
  `.config/shopware-project.yml`, `.shopware-project.yml` or
  `.shopware-project.yaml` is loaded. The file is deep-merged with its sibling
  `.local` override (e.g. `.config/shopware-project.local.yml`). Shop URL and
  Admin API credentials belong under `environments`; empty `-e` defaults to
  `environments.local`
- For both, the `.config/` file wins and is used for new projects; the
  root-level names are legacy and still supported, see
  `docs/adr/2026-08-18-project-config.md`
- Both schemas are generated from the config structs and embedded; after
  changing `internal/extension/config.go` or `internal/shop/config.go`,
  regenerate them with `go run ./scripts/schema.go`

## Development Patterns

### Command Structure

Subcommands live in `cmd/[group]/[group]_[subcommand].go` and are added to
their parent from an `init` function.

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
- Read the ADRs in `docs/adr/` that cover the area you change.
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
