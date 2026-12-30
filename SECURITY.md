# Security policy

## Reporting a vulnerability

Report vulnerabilities privately through
[GitHub's private vulnerability reporting](https://github.com/shopware/shopware-cli/security/advisories/new)
("Report a vulnerability" in the Security tab of this repository). Do not open
a public issue for a vulnerability.

Only the latest release is supported. Reproduce your finding against it before
reporting.

Read the trust model below first. Reports that fall outside of it are closed
and handled as regular bugs in the public issue tracker.

## Trust model

Shopware CLI is a developer tool. It runs on a developer machine or in CI, with
the privileges of the user who started it. It is not a service and has no
privilege boundary between itself and that user.

The CLI trusts:

- **The project or extension it is run on.** This includes
  `.shopware-project.yml`, `.shopware-extension.yml`, `composer.json`,
  `package.json`, `manifest.xml` and every other file in the working tree.
  These files configure hooks and build scripts that the CLI runs as shell
  commands by design. Running the CLI on a project is equivalent to running
  `composer install`, `npm install` or `make` in it: only do it with code you
  trust.
- **The user and the machine.** Command line arguments, environment variables,
  the user config, the local file system, other processes of the same user and
  the Docker daemon.
- **The systems the user configures**, such as a shop, an SSH host or a
  registry, with the data and credentials that are meant for them.

The CLI does not trust:

- **Data received over the network**: responses from a shop, the Shopware
  Account API and package registries, and downloaded archives.
- **Websites open in the user's browser and other hosts on the network**, with
  regard to the local listeners the CLI opens (for example the sign-in callback
  and the local proxy).
- **A configured system beyond its own scope**: a shop gets its own credentials
  and nothing else.

## In scope

A vulnerability is a way for a party the CLI does not trust to cross one of
these boundaries, for example:

- Remote input that leads to code execution or to file access outside of the
  intended target directory
- Credentials or tokens that are disclosed to a party they do not belong to,
  including through logs or telemetry
- A website or network host that abuses a local listener of the CLI
- A compromise of the release process: release binaries, Docker images and the
  GitHub Actions workflows of this repository

## Out of scope

- Anything that requires the victim to run the CLI on a malicious or
  manipulated project, extension or config file, such as crafted names, paths,
  symlinks, hooks or scripts. The author of that code can already execute
  commands through the documented hooks
- Anything that requires local access, the same user account, a modified
  environment (`PATH`, environment variables, user config) or a malicious
  Docker daemon
- Arguments and flags the user passes to the CLI themselves
- Features that do less than expected without an untrusted party being
  involved, such as incomplete anonymization or cleanup of a database dump.
  The recipient of a dump is chosen by the user
- Crashes, hangs and resource exhaustion of the CLI
- Vulnerable dependencies and scanner output without a demonstrated exploit
  through the CLI
- Missing hardening or best practices without a concrete attack
- Vulnerabilities in Shopware itself or in third-party tools the CLI runs
  (Composer, npm, PHPStan, ESLint and others). Report these to the respective
  project
- Reports without a working reproduction against the latest release

Hardening in these areas is still welcome. Open a
[public issue](https://github.com/shopware/shopware-cli/issues) or a pull
request instead.
