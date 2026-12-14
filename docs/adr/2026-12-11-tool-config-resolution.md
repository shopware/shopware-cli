---
title: Resolve tool configs per extension
status: Proposed
tags: [tooling, validation]
---

- Related: [Issue #2025](https://github.com/shopware/shopware-cli/issues/2025),
  [PR #2035](https://github.com/shopware/shopware-cli/pull/2035)

## Context

`extension` and `project` commands run the same tools, but read user configs
from different places. Today only the PHP tools (php-cs-fixer, PHPStan, Rector)
read user configs. ESLint, Stylelint, and Prettier always use the built-in
config.

For the PHP tools:

```mermaid
flowchart LR
    subgraph extension["extension validate / fix / format"]
        E{Config in extension root?} -->|yes| E1[Extension config]
        E -->|no| E2[Built-in config]
    end
    subgraph project["project validate / fix / format"]
        P{Config in project root?} -->|yes| P1[Project config for all extensions]
        P -->|no| P2[Built-in config for all extensions]
    end
```

`project` commands ignore configs in extensions, and `extension` commands ignore
the project's config. The same extension can pass `extension validate` and fail
`project validate`. Developers keep these configs in the project root, in each
extension, or both.

In `project` commands, php-cs-fixer and Rector run once per source directory,
and PHPStan runs once for all source directories together.

The CLI applies a project config to an extension by passing the config and the
extension's source directories as command-line arguments. It doesn't read or
change the config file. Each tool then decides how the passed directories and
the config's file selection combine. For the PHP tools:

| Tool         | Paths in config (`Finder::in()`, `paths`, `withPaths`) | Exclusions in config (`notPath()`, `excludePaths`, `withSkip`)                             |
| ------------ | ------------------------------------------------------ | ------------------------------------------------------------------------------------------ |
| php-cs-fixer | ignored; the passed directory is used                  | dropped with `--path-mode=override`                                                        |
| PHPStan      | not analysed, but still used to find classes           | still applied; if they cover the extension, PHPStan finds no files and the CLI reports it as skipped |
| Rector       | ignored; the passed directory is used                  | still applied; if they cover the extension, Rector reports no changes                      |

## Decision

`extension` and `project` commands resolve each tool's config for each
extension in the same order:

1. **Extension root:** the config is used as is, on the extension's source
   directories, which the CLI passes as arguments. Files the config selects
   outside them, such as `tests/`, aren't checked. Its exclusions apply within
   them. This applies whether the extension is inside a Shopware project or
   not.
2. **Project root,** if the extension is inside a Shopware project that has a
   config: the CLI passes the extension's source directories as arguments, which
   take precedence over the paths in the config. The CLI doesn't parse or
   rewrite the config. Its exclusions apply as each tool handles them (see the
   PHP tools table above). `extension` commands find the project root by walking
   up the directory tree.
3. **Built-in config.**

The first config found is used in full. Configs are not merged.

```mermaid
flowchart TD
    S[Extension, inside or outside a Shopware project] --> A{Config in extension root?}
    A -->|yes| A1[Use extension config as is]
    A -->|no| B{No extension config: inside a Shopware project with a config in its root?}
    B -->|yes| B1[Use project config on the extension's source directories]
    B -->|no| C[Use built-in config]
    A1 --> M[Merge results into one report]
    B1 --> M
    C --> M
```

`extension` commands apply this to one extension. `project` commands apply it to
every extension and merge the results into one report.

This applies to every tool that reads user configs. php-cs-fixer, PHPStan, and
Rector will follow it. ESLint, Stylelint, and Prettier will follow the same
order once they read user configs. Which file names each tool looks for is left
to its implementation.

ESLint, Stylelint, and Prettier resolve some patterns from the directory they
run in rather than from the config file: ESLint's `files` and `ignores`,
`.stylelintignore`, and `.prettierignore`. When they use a project config, the
CLI runs them from the project root and passes the extension's directories as
arguments.

### Validation ignores

`validation.ignore` entries hide findings after the tools ran. They can be set
in `.config/shopware-project.yml` and in an extension's
`.config/shopware-extension.yml`. Unlike tool configs, both lists apply: a
finding is hidden if it matches an entry from the project config or from the
config of the extension it belongs to.

- Project entries apply to findings of every extension.
- Extension entries apply only to findings inside that extension. Their paths
  are relative to the extension root.
- `extension` commands apply the project entries too when the extension is
  inside a Shopware project, so both commands hide the same findings.
- `extension validate --store-compliance` applies no entries, neither from the
  extension nor from the project, as it does today.

```mermaid
flowchart TD
    F[Finding] --> P{Matches a project ignore?}
    P -->|yes| H[Hidden]
    P -->|no| X{Extension of the finding has its own ignores?}
    X -->|no| S[Shown]
    X -->|yes| E{Matches one of them, path relative to the extension root?}
    E -->|yes| H
    E -->|no| S
```

## Consequences

- An extension is checked with the same config by `extension` and `project`
  commands. Results can still differ, because `extension` commands use a
  validation cache for PHP dependencies and `project` commands use the
  project's `vendor/`.
- PHPStan runs once for all extensions in `project` commands today. Extensions
  with their own config need separate runs. Running extensions that use the
  same config together is a possible performance optimization, left to the
  runtime work in #1715 and #1818.
- In a separate PHPStan run, an extension only sees classes of other extensions
  that Composer autoloads or that PHPStan discovers. PHPStan discovers classes
  in the config's `paths` and `scanDirectories`, even when the CLI passes other
  directories to analyse. The built-in config's `paths` is the whole project
  root, so it finds them. An extension or project config that limits its paths,
  used by an extension that depends on another extension not installed via
  Composer, adds that extension to `scanDirectories`, as SwagMigrationMagento
  does for SwagMigrationAssistant. The CLI doesn't add them.
- php-cs-fixer uses `--path-mode=intersection` for an extension config
  (PR #2035) and `--path-mode=override` for a project config.
- If ESLint ran from the extension's directory with a project config, its
  `files` patterns would match nothing. ESLint then checks the files without
  rules and reports no findings, so validation passes without checking
  anything. Running from the project root avoids this.
- When an extension uses the project config, its exclusions behave differently
  per tool: PHPStan and Rector skip excluded files, php-cs-fixer checks them.
  If the project config excludes the whole extension, PHPStan finds no files
  and the CLI reports it as skipped, and Rector reports no changes. Neither
  checks anything. The CLI keeps each tool's behaviour and doesn't rewrite user
  configs.
- An extension's ignores no longer stop at `builtin` in `project` commands;
  they apply to every tool, as in `extension` commands.
- Ignores only hide findings. A project can't show a finding that an extension
  ignores.
- An extension entry with only an `identifier` hides that finding in its own
  extension, not in the whole project.
- Merged reports deduplicate findings and use paths relative to either the
  project root or the extension root (depending on the command invoked).
- Follow-up: user configs for ESLint, Stylelint, and Prettier, and PHP
  dependencies.
