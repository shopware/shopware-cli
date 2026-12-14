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

When a project config is applied to an extension's source directories, the
tools handle the config's file selection differently:

| Tool         | Paths in config (`Finder::in()`, `paths`, `withPaths`) | Exclusions in config (`notPath()`, `excludePaths`, `withSkip`)                             |
| ------------ | ------------------------------------------------------ | ------------------------------------------------------------------------------------------ |
| php-cs-fixer | replaced by the passed directory                       | dropped with `--path-mode=override`                                                        |
| PHPStan      | replaced by the passed directory                       | still applied; if they cover the extension, PHPStan fails with "No files found to analyse" |
| Rector       | replaced by the passed directory                       | still applied; if they cover the extension, Rector reports no changes                      |

## Decision

`extension` and `project` commands resolve the config for each extension in the
same order:

1. **Extension root:** the config is used as is, including the files it
   selects and excludes. This applies whether or not the extension is inside a
   Shopware project.
2. **Project root,** if the extension is inside a Shopware project that has a
   config: the config's paths are replaced by the extension's source
   directories. Its exclusions apply as each tool handles them (see the table
   above). `extension` commands find the project root by walking up the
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
    A1 --> G[Group extensions by the config they use]
    B1 --> G
    C --> G
    G --> R[Run each tool once per group]
    R --> M[Merge results into one report]
```

`extension` commands apply this to one extension. `project` commands apply it to
every extension, group extensions that use the same config, run each tool once
per group, and merge the results into one report.

This covers php-cs-fixer, PHPStan, and Rector.

## Consequences

- An extension is checked with the same config by `extension` and `project`
  commands. Results can still differ, because `extension` commands use a
  validation cache for PHP dependencies and `project` commands use the
  project's `vendor/`.
- Example: a project with 40 extensions, 3 of which have their own PHPStan
  config, has 4 groups: the 37 extensions using the project config, and one
  group for each of the 3 extensions. PHPStan runs 4 times instead of once.
  php-cs-fixer and Rector already run once per source directory, so their
  number of runs doesn't change.
- PHPStan only finds classes of extensions that are analysed in the same run or
  autoloaded by Composer. A group that contains only some extensions reports
  classes from the others as not found. Passing the source directories of all
  other extensions as `scanDirectories` resolves this.
- php-cs-fixer uses `--path-mode=intersection` for an extension config
  (PR #2035) and `--path-mode=override` for a project config.
- When an extension uses the project config, its exclusions behave differently
  per tool: PHPStan and Rector skip excluded files, php-cs-fixer checks them.
  If the project config excludes the whole extension, PHPStan fails with "No
  files found to analyse" and Rector reports no changes without checking
  anything. The CLI keeps each tool's behaviour and doesn't rewrite user
  configs.
- Merged reports deduplicate findings and use paths relative to either the project
  root or the extension root (depending on the command invoked).
- Follow-up: ESLint, Stylelint, Prettier, `validation.ignore`, and PHP
  dependencies.
