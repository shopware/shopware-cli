---
title: Containerized QA execution
status: Proposed
tags: [tooling, qa, containers]
---

- Related: [Issue #1713](https://github.com/shopware/shopware-cli/issues/1713),
  [Issue #1672](https://github.com/shopware/shopware-cli/issues/1672)
- Related: [Execution and runtime model](2026-11-10-execution-runtime-model.md)
- Related: [Unified tool results and output](2026-10-22-unified-tool-results.md)

## Context

Validation, fixing and formatting should run without depending on a working
PHP and Node.js installation on the host. Consistent runtime and tool versions
across development and CI reduce "works on my machine" differences, particularly
for Docker-managed projects whose host tooling may differ from the project.

Most QA tools need neither a running Shopware nor a database. A dedicated
tooling container avoids starting an entire stack or relying on a web image
that may lack the tools. The CLI already handles tool preparation,
configuration generation and reporting, so wrapping its QA commands can reuse
that workflow.

The execution and runtime model defines the shared process API. This decision
uses that API for containerized QA and selects the initial image and dispatch
policy.

## Decision

Run complete QA commands in a disposable Shopware CLI container when
containerized execution is selected. Keep direct execution for local projects
and when the CLI already runs inside the tooling image, including CI.

The orchestration layer handles dispatch and process lifecycle, while the
existing QA workflow runs inside the selected environment.

### Tooling image

Two existing images are suitable starting points:

| Image | Approach |
| --- | --- |
| Shopware CLI image | Includes the CLI and its QA tools, allowing a complete QA command to run inside the container. |
| Development image used by project creation and the local stack (`docker-dev`) | Provides the PHP and Node.js environment, with QA tooling prepared for execution there. |

Start with the Shopware CLI image. Always select the tag
`<cli-version>-php-<php-version>`, matching the currently running CLI version
and the PHP version selected for the QA run. A project selects the PHP version
with `php_version` and then `docker.php.version`, the same order as for its own
image. Without either, and for standalone extension commands, the default is
PHP 8.3. A development build has no published image and uses the local image
`shopware-cli:dev-php-<php-version>`, which `mise run docker-image` builds.
`SHOPWARE_CLI_TOOLING_IMAGE` replaces the selected image.

Wrapping the existing QA command requires few changes and preserves tool
preparation and reporting inside the CLI. The image choice is separate from the
executor contract. A possible second phase could migrate QA to the development
image, but that decision remains open. Such a change would adapt the image
contents and target setup while retaining the wrapped CLI command as the
execution boundary.

### Execution policy

Run a complete validate, fix or format operation in the selected CLI image.
Dispatch before host prerequisite checks. The host CLI is the wrapper. The CLI
in the container is the wrapped CLI and runs the workflow through its local
runtime. The image sets the marker `SHOPWARE_CLI_TOOLING_CONTEXT`, which
prevents recursive container dispatch. One container runs the complete
workflow, including any generated tool configurations. The same approach wraps
standalone extension commands without introducing container handling into each
tool.

| Operating mode | QA execution |
| --- | --- |
| Local project, CLI on the host | Direct QA execution with host tooling. |
| Docker-managed project, CLI on the host | Disposable CLI tooling container, independent of the development stack. |
| CLI already in the tooling image, including CI | Direct QA execution inside the image. |

The `--runtime` flag of the QA commands selects the mode with `local` or
`docker`. Without the flag, a project command follows the `type` of its
selected environment, and a standalone extension command runs locally. Extension
configuration can later select the mode between the flag and local execution.
A project configuration that cannot be read selects no container unless the
flag asks for one, so the local run reports the problem. Engine availability
validates the selection and never silently changes it.

### Dispatch through the orchestration API

The QA command uses the orchestration API to launch the containerized CLI. The
verifier retains tool execution and QA reporting. It decides whether a QA
command runs in a container and what the exit code of the wrapped CLI means.
Application wiring in `orchestration` selects the image, describes the
container and starts the wrapped CLI. The Docker runtime implements the shared
command execution contract directly. A wrapped command looks as follows:

```go
options, err := orchestration.WorkspaceContainerOptions(ctx, phpVersion, source, directory)
if err != nil {
    return err
}

runner := executor.New(orchestration.NewContainerRuntime(options))

exitCode, err := orchestration.RunWrappedCLI(ctx, runner, directory, os.Args[1:], streams)
```

`source` is a project or standalone extension directory and `directory` the
working directory of the host CLI. Both are mounted at their host paths, so the
wrapped CLI receives the original path arguments and the paths in its output
are valid on the host. A symlinked path is also mounted at its real
path. A working directory outside the source is mounted read-only. On Linux the
container runs as the calling user, so written files never belong to root.

`orchestration.DefaultContainerOptions` describes what every container of the
CLI image gets:

- The image's entrypoint scripts run before the command.
- The home directory is a directory in the CLI's cache directory. It keeps
  Composer and npm caches between runs and is shared by all projects.
- The user configuration file and Composer's `auth.json` are mounted read-only.
- The CLI's own `SHOPWARE_*` settings, the CI variables, proxy settings,
  `COMPOSER_AUTH`, `PROJECT_ROOT` and the timezone are passed as variables.
  Variables that the project configuration refers to are passed too, so the
  wrapped CLI reads the same configuration. Settings that name a host path are
  not passed. A variable the engine cannot take, such as a multi-line or very
  large value, is skipped with a warning.

`RunWrappedCLI` starts `shopware-cli --no-ai-hint` with the original
arguments, without `--runtime`. The wrapped CLI therefore selects no runtime
and runs locally. It generates tool configurations and runs the existing
workflow. Its output reaches the caller's streams. When both streams share one
destination, the output is merged inside the container to keep its order. The
wrapper preserves the failure status. Exit code 0 is a success. Exit code 1
means the wrapped CLI reported findings or a failure itself, so the wrapper
fails without another message. Any other code is reported as an error.

### Telemetry

The wrapped CLI reports its command and tool events like any other CLI, with
the wrapper's user ID and telemetry settings. The wrapper sends
`shopware_cli.command.wrapper` in place of its command event, so a wrapped run
counts once in the existing QA statistics. Both add the `runtime` tag. A run
that fails before its container starts reports only the wrapper event.

### Delivery and verification

Deliver this after the local and disposable Docker execution capabilities of the
shared API. QA can ship independently of stack, proxy and SSH migration.
Container dispatch is the default for Docker-managed projects. Standalone
extension commands stay local unless `--runtime docker` is given. Their
workspace layouts, such as mounts for paths and symlinks outside the extension
directory, must be settled before dispatch can become their default.

Dispatch tests supply `executor.New(testRuntime)` to `RunWrappedCLI` to inspect
the wrapped command and simulate output and failures. Selection tests verify
that dispatch is not repeated inside the image.
Verifier tests continue to cover parsing, findings and reporting. Native checks
must verify findings, report formats, exit codes and persisted fixes, including
that dry-run leaves source files unchanged and cancellation cleans up the
owned container.

## Consequences

Developers can run QA without maintaining matching PHP and Node.js installations
on the host. The same tooling image supports development and CI, independently
of the development stack. A complete QA operation shares one container and
reuses the CLI's tool configuration and reporting behavior.

The integration stays small because the command wrapper is the execution
boundary. Image selection and workspace setup live in application wiring, while
the verifier keeps its existing responsibilities. A later image change can
retain that boundary.

The container home is shared between projects and is no sandbox. Tools run
project code in the container as they do on the host, and the passed variables
are visible to anyone who can inspect the container.

The tooling image becomes part of the release workflow. CLI and tool versions
must remain compatible, and mounted files must preserve the expected reports
and changes. Local and containerized execution need verification against the
same QA behavior.
