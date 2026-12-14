---
title: Resolve PHP tool configs per extension
status: Proposed
tags: [tooling, validation]
---

- Related: [Issue #2025](https://github.com/shopware/shopware-cli/issues/2025),
  [PR #2035](https://github.com/shopware/shopware-cli/pull/2035)

## Context

`extension` and `project` commands run the same PHP tools (php-cs-fixer,
PHPStan, Rector), but read user configs from different places:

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
the config's file selection combine:

| Tool         | Paths in config (`Finder::in()`, `paths`, `withPaths`) | Exclusions in config (`notPath()`, `excludePaths`, `withSkip`)                             |
| ------------ | ------------------------------------------------------ | ------------------------------------------------------------------------------------------ |
| php-cs-fixer | ignored; the passed directory is used                  | dropped with `--path-mode=override`                                                        |
| PHPStan      | ignored; the passed directory is used                  | still applied; if they cover the extension, PHPStan fails with "No files found to analyse" |
| Rector       | ignored; the passed directory is used                  | still applied; if they cover the extension, Rector reports no changes                      |

## Decision

`extension` and `project` commands resolve the config for each extension in the
same order:

1. **Extension root:** the config is used as is, including the files it
   selects and excludes. This applies whether or not the extension is inside a
   Shopware project.
2. **Project root,** if the extension is inside a Shopware project that has a
   config: the CLI passes the extension's source directories as arguments,
   which take precedence over the paths in the config. The CLI doesn't parse or
   rewrite the config. Its exclusions apply as each tool handles them (see the
   table above). `extension` commands find the project root by walking up the
   directory tree.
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

This covers php-cs-fixer, PHPStan, and Rector.

## Consequences

- An extension is checked with the same config by `extension` and `project`
  commands. Results can still differ, because `extension` commands use a
  validation cache for PHP dependencies and `project` commands use the
  project's `vendor/`.
- PHPStan runs once for all extensions in `project` commands today. Extensions
  with their own config need separate runs. Running extensions that use the
  same config together is a possible performance optimization, left to the
  runtime work in #1715 and #1818.
- An extension with its own PHPStan config that depends on another extension
  not installed via Composer can't see that extension's classes. The extension
  adds the other extension to `scanDirectories` in its own config, as
  SwagMigrationMagento does for SwagMigrationAssistant. The CLI doesn't add
  them.
- php-cs-fixer uses `--path-mode=intersection` for an extension config
  (PR #2035) and `--path-mode=override` for a project config.
- When an extension uses the project config, its exclusions behave differently
  per tool: PHPStan and Rector skip excluded files, php-cs-fixer checks them.
  If the project config excludes the whole extension, PHPStan fails with "No
  files found to analyse" and Rector reports no changes without checking
  anything. The CLI keeps each tool's behaviour and doesn't rewrite user
  configs.
- Merged reports deduplicate findings and use paths relative to either the
  project root or the extension root (depending on the command invoked).
- Follow-up: ESLint, Stylelint, Prettier, `validation.ignore`, and PHP
  dependencies.
