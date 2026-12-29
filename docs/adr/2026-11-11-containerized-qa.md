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

Use the Shopware CLI image, because wrapping the existing QA command
requires few changes and keeps tool preparation and reporting inside the CLI.
Select the tag `<cli-version>-php-<php-version>` for the running CLI version. A
project sets the PHP version with `php_version` and then `docker.php.version`.
Without either, and for standalone extension commands, it is PHP 8.3. A
development build uses the local image `shopware-cli:dev-php-<php-version>`
from `mise run docker-image`. `SHOPWARE_CLI_TOOLING_IMAGE` replaces the image.
The image choice is separate from the executor contract.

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

The `--runtime` flag of the QA commands selects the mode with `local`, `docker`
or `podman`. Without the flag, a project command follows the `type` of its
selected environment and a standalone extension command runs locally. A project
configuration that cannot be read selects no container unless the flag asks
for one.

The engine of an environment of type `docker` is the one pinned
in `SHOPWARE_CLI_CONTAINER_RUNTIME`, then the one pinned as `container.runtime`
in the project configuration, then the first installed one of Docker and
Podman, in that order. A named engine is never replaced by another one.
`--verbose` shows the selected runtime and the reason for it.

In a CI environment an environment of type `docker` selects no container,
because pipelines ran these commands on the host before containers existed. The
`--runtime` flag and `SHOPWARE_CLI_CONTAINER_RUNTIME` select one there as well.

### Dispatch through the orchestration API

The QA command uses the orchestration API to launch the containerized CLI. The
verifier retains tool execution and QA reporting. Application wiring in
`orchestration` decides whether a command runs in a container, selects the
engine and the image, describes the container, starts the wrapped CLI and
interprets its exit code. The container runtimes implement the shared command
execution contract directly. A command calls one entry point and runs itself
when no container is selected. A later command that runs in the CLI image uses
the same entry point:

```go
ran, err := orchestration.RunInContainer(ctx, orchestration.WrappedCommand{
    Args:    os.Args[1:],
    Source:  source,
    Runtime: runtimeFlag,
    Project: projectSettings, // nil outside a project
})
if ran {
    return err
}
```

`RunInContainer` builds on `WorkspaceContainerOptions`, which describes the
container, and on `RunWrappedCLI`, which starts the CLI in it.

`Source` is a project or standalone extension directory. It and the working
directory of the host CLI are mounted at their host paths, so
path arguments and paths in the output stay valid. A working directory outside
the source is read-only, and one that the image brings itself, such as `/tmp`,
is not mounted. On Linux the container runs as the calling user.

A project lists further host paths in `docker.additional_mounts`. They are
mounted writable at their host paths, so symlinks to them work. Relative
entries start at the project directory. The container never gets a path outside
the project that the user did not name. When an extension of the project is a
symlink to a place the container does not see, the command fails before the
container starts and names the missing path. Extensions in
`validation.ignore_extensions` are left out of this check.

A standalone extension can refer to files of the project it is developed in,
for example in its PHPStan configuration or in a Composer path repository. When
a selected tool needs such a file and the container does not see it, the
command fails before the container starts. The error names the directory to
start it from, or only `--runtime local` when that directory cannot be mounted.

The container also gets a home directory in the CLI's cache directory, which
keeps Composer and npm caches between runs, and the user configuration and
Composer's `auth.json` as read-only files. The CLI's `SHOPWARE_*` settings, CI
variables, proxy settings, `COMPOSER_AUTH` and the variables that the project
configuration refers to are passed. A variable the engine cannot take is
skipped with a warning.

`RunWrappedCLI` starts the CLI with the original arguments, without
`--runtime`, so the wrapped CLI runs the existing workflow locally. Exit code
0 is a success. Exit code 1 means the wrapped CLI already reported findings or
a failure, so the wrapper fails without another message. Any other code is
reported as an error.

### Telemetry

The wrapped CLI reports its events as usual, with the wrapper's user ID and
telemetry settings. The wrapper sends `shopware_cli.command.wrapper` in place
of its command event, so a wrapped run counts once. Both add the `runtime` tag.

### Delivery and verification

Deliver this after the local and disposable Docker execution capabilities of the
shared API. QA can ship independently of stack, proxy and SSH migration.
Container dispatch is the default for Docker-managed projects. Standalone
extension commands stay local unless `--runtime` names an engine.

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
the verifier keeps its existing responsibilities. It also knows which paths
outside an extension its tools need.

The container home is shared between projects and is no sandbox. Tools run
project code in the container as they do on the host, and the passed variables
are visible to anyone who can inspect the container.

The tooling image becomes part of the release workflow. CLI and tool versions
must remain compatible, and mounted files must preserve the expected reports
and changes. Local and containerized execution need verification against the
same QA behavior.
