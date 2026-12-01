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
  - **Run tests**: `go test ./...`
  - **Run specific test**: `go test ./[package_path]`
  - **Verbose test output**: `go test -v ./...`

### Code Quality

- **Prefer Go 1.24 packages** like slices package
- **Check Go modules**: `go mod tidy`
- **Format code**: `go fmt ./...`
- **Run static analysis**: `go vet ./...`
- **Introduce constants for values / strings used repeatedly**

## Architecture Overview

### Core Command Groups

1. **`account/`** - Shopware Account management (login, companies, extensions)
2. **`extension/`** - Extension development tools (build, validate, AI
   assistance)
3. **`project/`** - Shopware project management (creation, configuration,
   deployment)

### Key Internal Packages

- **`internal/verifier/`** - Code quality tools (PHPStan, ESLint, Twig linting)
- **`internal/account-api/`** - Shopware Account API integration
- **`internal/system/`** - System utilities (PHP/Node detection, filesystem)
- **`internal/packagist/`** - Composer/Packagist integration
- **`internal/llm/`** - AI integration (OpenAI, Gemini, OpenRouter)
- **`internal/html/`** - Twig + HTML parsing and formatting
- **`internal/git/`** - Git operations
- **`internal/ci/`** - CI/CD configuration generation
- **`internal/deployment/`** - Defines backend capabilities and initialization
  inputs
  - **`internal/deployment/backend/`** Selects an implementation from project
  configuration
  - **`internal/deployment/ssh/`** owns SSH transport, release layout,
  and multi-host coordination.

The experimental `project deploy` commands require the `deployment` build tag
(for now).

### Shopware Extension System

The CLI supports three Shopware extension types:

- **Platform Plugins**: Standard Shopware 6 plugins with `composer.json`
- **Shopware Apps**: App system extensions with `manifest.xml`
- **Shopware Bundles**: Custom bundle implementations

Extension detection is automatic based on file presence. Each type has specific
build, validation, and packaging rules.

### Configuration Files

- **`<user config dir>/shopware-cli/config.yaml`** - Optional user preferences
  (`telemetry`, `no_update_hint`), loaded by `internal/userconfig`; path can be
  overridden with `SHOPWARE_CLI_CONFIG`. Never written by the CLI
- **`.config/shopware-extension.yml` / `.shopware-extension.yml` /
  `.shopware-extension.yaml`** - Extension-specific settings (schema:
  `internal/extension/config_schema.json`, embedded and exposed via
  `shopware-cli extension config-schema`). Only one file is loaded and the first
  is preferred / used for new projects, the others are legacy and still
  supported
- **`.config/shopware-project.yml` / `.shopware-project.yaml` /
  `.shopware-project.yml`** - Project-specific settings (schema:
  `internal/shop/config_schema.json`, embedded and exposed via
  `shopware-cli project config-schema`). Shop URL and Admin API credentials
  belong under `environments`; empty `-e` defaults to `environments.local`. An
  environment's `type` is `local`, `docker`, or `ssh`; `ssh` targets point at a
  remote host via `ssh.host`/`ssh.user`/`ssh.directory` and run commands through
  a multiplexed SSH connection (database connections are tunneled
  automatically). Only one file is loaded and the first is preferred / used for
  new projects, the others are legacy and still supported

## Development Patterns

### Command Structure

Commands follow Cobra CLI patterns with:

- Main command in `cmd/[group]/[group].go`
- Subcommands in `cmd/[group]/[group]_[subcommand].go`
- Service containers for dependency injection

### Testing Strategy

- Unit tests alongside source files (`*_test.go`)
- Use testify assert for test assertions (`github.com/stretchr/testify/assert`)
- Test data in `testdata/` directories
- Integration tests use real extension samples in `testdata/`
- Prefer assert.ElementsMatch on lists to ignore ordering issues
- Use t.Setenv for environment variables
- Use t.Context() for Context creation in tests

### Error Handling

- Use structured logging via `go.uber.org/zap`
- Context-based logging: `logging.FromContext(ctx)`
- Graceful error reporting to users

### Conventions

- Follow `docs/COMMAND_CONVENTIONS.md` for every command, flag and message.
- Follow `docs/TELEMETRY.md` for implementing telemetry around newly implemented
  or existing features.

### Documentation

- Developer docs for contributors to the CLI belong into this repos `./docs`
  directory, either as an ADR (following `./docs/adr/YYYY-MM-DD-template.md`) or
  a dedicated Markdown file. Only important things should be documented here and
  not every small change. Ask if unsure.
- User docs for end-users of the CLI belong into a separate repository, found
  under <https://github.com/shopware/docs>
  - Suggest to update the docs based on the changes you made, when they are user
    facing
  - Ask for an existing local checkout of that docs repository or if you are
    allowed to clone it next to the current CLI repo
