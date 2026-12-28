---
title: CI caching strategy
status: Proposed
tags: [ci, caching, validation]
---

- Related: [Issue #1856](https://github.com/shopware/shopware-cli/issues/1856),
  [Issue #1570](https://github.com/shopware/shopware-cli/issues/1570),
  [Issue #1634](https://github.com/shopware/shopware-cli/issues/1634),
  [Issue #1678](https://github.com/shopware/shopware-cli/issues/1678)

## Context

Users of Shopware CLI can create a project with a ready-made CI setup or use our
shared actions and components in their own workflows. Their CI runners usually
start empty. Without a cache, `extension validate` and `project validate`
install the validation tools and analyse all code again on every run. For
extensions, they also install the Composer dependencies again. Users wait longer
for their results with every tool we add.

The workflows we offer are spread over the project templates in this repository,
the actions in `shopware/github-actions` and the GitLab components in
`shopware/ci-components`. Each of them handles caching differently or not at
all. We need common rules that also work for future workflows.

## Decision

Users get a CI setup with sensible caching without having to know what Shopware
CLI stores and where. It is their CI system, so we only provide defaults that
they can change or turn off.

The CLI writes reusable data to stable paths. Our workflows keep these paths
between runs with the cache of the CI system, such as `actions/cache` on GitHub
and `cache:` on GitLab.

The asset cache is an exception. The CLI manages it itself and uses the GitHub
Actions cache directly where it is available. On GitLab, built assets are not
kept between runs for now. This ADR does not change either.

### What gets cached

Our workflows cache data that is slow to create and safe to reuse. A missing or
outdated cache may only make a run slower and must never change its result.
Paths that can contain credentials are not cached.

For validation these are:

| Path | Content |
| --- | --- |
| `<cli-cache>/tools/<cli-version>` | Validation tools, already part of the Docker image |
| `var/cache/shopware-cli/phpstan/resultCache.php` | PHPStan results |
| Cache directory of Composer | Downloads of the dependencies `extension validate` installs |

`<cli-cache>` is `SHOPWARE_CLI_CACHE_DIR` or `shopware-cli` in the cache
directory of the user. `var/cache` is relative to the project or extension. The
CLI always stores the PHPStan results there, also for projects and extensions
with their own `phpstan.neon`.

Workflows must not cache the whole `var/cache/shopware-cli` directory, because
PHPStan can write environment variables of the job into other files there, which
may include secrets.

The installed dependencies of projects and extensions are never cached, only the
downloads of Composer and npm. For projects, our GitHub actions already have a
Composer cache. `build-project-action` brings its own, and
`project-validate` uses the one of `ramsey/composer-install`. Both stay as they
are.

Validation does not install npm packages of a project or extension, so it needs
no npm cache. Build jobs do, and there the npm downloads are cached in addition
to Composer.

The CLI and its tools have to handle outdated data in these paths. For example,
`extension validate` runs `composer update` on every run, so it only uses the
downloads that still match. What the CLI does not notice has to be part of the
cache key, such as another platform for the validation tools.

Workflows of users can rely on these paths too, so tests must ensure that
nobody moves one by accident.

### Defaults for users

We maintain the paths, keys and defaults in our shared actions, components and
templates. Users can turn our caching off or replace it with their own.

On GitHub, the shared actions only cache the validation paths from the table if
the workflow sets `cache: true`. Our template does that for new projects.
Existing projects keep their current behavior until they add it:

```yaml
- name: Project Validate
  uses: shopware/github-actions/project-validate@main
  with:
    cache: true
```

On GitLab, the caching is part of the component. Projects can override single
settings of `cache:` for the job or turn it off with `cache: []`.

### When caches are reused and updated

| Cache | Reused | Updated |
| --- | --- | --- |
| Validation tools on GitHub | With the same CLI version and platform | Never, saved once after the first successful job |
| Validation data on GitHub | With the same PHP version and `--check-against` value | After every successful job on a new commit |
| Validation data on GitLab | With the same PHP version | After every job, also with findings |

Without a matching cache, a run starts empty and is only slower. This is the
case on the first run, when one of the values in the table changes or when the
CI system has deleted the cache.

The tools decide which parts of a reused cache they use:

- Composer only takes the downloads it needs.
- PHPStan normally analyses only new and changed files, and the files that
  depend on them.
- PHPStan analyses everything again if the installed dependencies have changed.
  It also does this if its last full analysis is more than seven days old.

On GitHub, the cache of the validation data works like this:

```mermaid
flowchart TD
    A{"Cache from an earlier run on<br/>this branch or pull request?"} -->|Yes| C["Start from the latest one"]
    A -->|No| B{"Cache of the target<br/>or default branch?"}
    B -->|Yes| C
    B -->|No| D["Start empty"]
    C --> E["Run the job"]
    D --> E
    E --> F{"Job successful and no cache<br/>for this commit yet?"}
    F -->|Yes| G["Save a new cache"]
    F -->|No| H["Save nothing"]
```

### How branches share caches

A run reuses the broadest stable state that the CI system lets it access:

- **GitHub:** Pull requests can read the cache of their target or default branch
  if the workflow also runs there. They cannot change it.
- **GitLab:** Merge requests share one cache, separate from protected branches.
  If a Maintainer or Owner starts the pipeline, it uses the cache of the
  protected branches instead and can change it.

These are the defaults of both systems. Our workflows keep them, because later
runs execute code from the cache.

### Caching on GitHub

The validation tools and the validation data are cached separately, because they
change at different times. This is the example for `extension-verifier`.
`project-validate` works the same way, but leaves out the Composer directory
because it already has a Composer cache:

```yaml
- name: Prepare caching
  id: versions
  if: inputs.cache == 'true'
  shell: bash
  run: |
    echo "cli=$(shopware-cli --version | awk '{print $NF}')" >> "$GITHUB_OUTPUT"
    echo "php=$(php -r 'echo PHP_MAJOR_VERSION . "." . PHP_MINOR_VERSION;')" >> "$GITHUB_OUTPUT"
    echo "SHOPWARE_CLI_CACHE_DIR=${SHOPWARE_CLI_CACHE_DIR:-$HOME/.cache/shopware-cli}" >> "$GITHUB_ENV"
    echo "COMPOSER_CACHE_DIR=$(composer config --global cache-dir)" >> "$GITHUB_ENV"

- name: Cache validation tools
  if: inputs.cache == 'true'
  uses: actions/cache@v6
  with:
    path: ${{ env.SHOPWARE_CLI_CACHE_DIR }}/tools
    key: shopware-cli-tools-${{ runner.os }}-${{ runner.arch }}-${{ steps.versions.outputs.cli }}

- name: Cache validation data
  if: inputs.cache == 'true' && inputs.action == 'check'
  uses: actions/cache@v6
  with:
    path: |
      var/cache/shopware-cli/phpstan/resultCache.php
      ${{ env.COMPOSER_CACHE_DIR }}
    key: shopware-cli-extension-validate-php${{ steps.versions.outputs.php }}-${{ inputs.check-against }}-${{ github.sha }}
    restore-keys: |
      shopware-cli-extension-validate-php${{ steps.versions.outputs.php }}-${{ inputs.check-against }}-
```

The key of the validation data contains `check-against`, because jobs for
different values can run in parallel and must not block each other's cache. It
ends with the commit, because GitHub never overwrites a cache. `restore-keys`
finds the latest cache of an earlier commit.

Users can move the cache directories of the CLI and Composer, so the first step
reads them. They are passed through `$GITHUB_ENV`. With `inputs` or `steps`, the
cache may not be saved if users call our action from their own composite action.

### Caching on GitLab

GitLab overwrites the cache after every job, so a fixed key is enough. The
validation tools are part of the image:

```yaml
validate:
  variables:
    COMPOSER_HOME: ${CI_PROJECT_DIR}/.composer
  cache:
    key: shopware-cli-project-validate-php$[[ inputs.php_version ]]
    when: always
    paths:
      - .composer/cache/
      - var/cache/shopware-cli/phpstan/resultCache.php
```

GitLab can only cache paths inside the project directory, which is why
`COMPOSER_HOME` is moved there. Only its `cache` directory is cached, because
`COMPOSER_HOME` can also contain an `auth.json`.

### Adding a cache to a workflow

Before we add a cache to a workflow we offer, we answer these questions:

1. Does it save users a noticeable amount of time?
2. What makes the data unusable, and does the CLI or the key cover that?
3. Can it contain credentials or private data, such as paid packages?

If a simple key is good enough, we prefer it over one that reuses a bit more
data.

## Alternatives

- **Caching inside the CLI:** The CLI could use the GitHub Actions cache for
  validation as it does for assets. Users would not have to know any paths, even
  in their own workflows. However, GitHub does not pass the required token to
  `run:` steps, and the CLI would depend more on a single CI system.
- **Caching only in the templates:** Every project would get its own copy of the
  paths and keys, which we could not correct later.
- **A hash of `composer.json` or `composer.lock` as the key on GitHub:** This
  works well for downloads, but the PHPStan results would not be updated until
  the file changes.
- **Separate steps to restore and save on GitHub:** They could also save the
  cache when the validation reports findings. This makes every workflow longer
  and only helps projects that rarely pass the validation.

## Consequences

- New projects get faster validation on GitHub and GitLab without setting up
  caching themselves. Existing GitHub projects have to turn it on.
- On GitHub, a project that always has findings does not get a cache, because
  caches are only saved after a successful job.
- Composer has to unpack the dependencies of extensions on every run. Caching
  `vendor/` would save a few more seconds, but needs a special rule for
  extensions and paths that are internal to the CLI.
- We have to measure how much time the caches save in CI before our template
  turns them on.
- Moving a cache path breaks the caching in workflows users wrote themselves.
  They need the paths and an example in the user documentation.
