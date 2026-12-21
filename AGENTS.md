# AGENTS.md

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
- **`internal/orchestration/`** - Command execution with `runtime` contracts,
  `runtime/local` for host processes, `runtime/docker` for disposable
  containers, `runtime/podman` as the Docker runtime on the Podman client, and
  `executor` for commands with PHP and Node.js builders. Commands get their
  executor from `orchestration.NewExecutor()` (see
  `docs/adr/2026-11-10-execution-runtime-model.md`). A command that runs in
  containers describes them with `runtime.ContainerOptions`, usually from
  `orchestration.DefaultContainerOptions`, and uses
  `executor.New(orchestration.NewContainerRuntime(engine, options))`. Outside of
  tests, only `orchestration` imports the runtime implementations, and the
  runtime implementations never import the `executor`. Tests of code that runs
  commands use the fake runtime in `runtime/runtimetest` and pass it explicitly
  through `executor.New`. Only tests of process behaviour start real processes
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
`GOFLAGS=-tags=deployment mise run lint`. When removing the tag requirement,
update the availability check in `skills/shopware-cli-deployment/SKILL.md`.

### Containerized QA

`validate`, `fix` and `format` of both command groups accept `--runtime`
(`local`, `docker`, `podman`). With `docker` or `podman` the host CLI starts
itself again in its own image with the same arguments, without `--runtime` (see
`docs/adr/2026-11-11-containerized-qa.md`). For a project environment of type
`docker`, `orchestration.SelectRuntime` takes the engine from
`SHOPWARE_CLI_CONTAINER_RUNTIME`, then from `container.runtime` in the project
config, then the first installed engine, Docker before Podman. In CI
(`system.IsCIEnvironment`) only `--runtime` and the variable select a container.
`--verbose` shows the decision and every command a runtime starts. A command
that can run in a container calls `orchestration.RunInContainer` with an
`orchestration.WrappedCommand` first and runs itself when that reports false.
`RunInContainer` selects the runtime and starts the wrapped CLI. A project
command passes `shop.ReadContainerSettings` as the command's `Project`.
`orchestration.RunWrappedCLI` starts the wrapped CLI, and
`orchestration.WorkspaceContainerOptions` describes its container. The image
sets `SHOPWARE_CLI_TOOLING_CONTEXT`, so a CLI in the image never starts another
container. `SHOPWARE_CLI_TOOLING_IMAGE` replaces the image. A development build
uses the local image from `mise run docker-image`. Podman has its own image
store, so build the image there with
`CONTAINER_ENGINE=podman mise run docker-image`.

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
  `environments.local`. An environment of type `docker` makes
  `project validate`, `fix` and `format` run in a container of the CLI image
- For both, the `.config/` file wins and is used for new projects; the
  root-level names are legacy and still supported, see
  `docs/adr/2026-08-18-project-config.md`
- Both schemas are generated from the config structs and embedded; after
  changing `internal/extension/config.go` or `internal/shop/config.go`,
  regenerate them with `go run ./scripts/schema.go`
- `project config env` manages `environments`. The guided menu in
  `cmd/project/project_config_env_wizard.go` uses `huh` forms and prints
  results one environment at a time. The scriptable `list`, `add`, `edit`,
  `test` and `remove` commands use the same forms for missing input.
  `list --refresh` tests all targets before printing the table or JSON.
  `internal/shop/config_environments.go` edits the file in place through
  `yaml.Node` to preserve comments, key order and `${VAR}` references.
  `internal/environment` tests the connection, configuration and capabilities.
  It stores results only in the machine's CLI cache directory. Editing an
  environment marks it as untested again.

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
