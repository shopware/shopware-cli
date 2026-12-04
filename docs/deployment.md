# Deployment

> **Work in progress.** The `project deploy` commands are experimental and only
> compiled with the `deployment` build tag.

Build and test with the tag:

```bash
go build -tags deployment -o ./bin/shopware-cli .
mise run test -- -tags deployment ./cmd/project ./internal/deployment/... ./internal/phar
```

The payload tests need PHP installed locally.

## Remote PHP payload

- Entry points live in `internal/deployment/ssh/php/commands`, shared functions
  in `php/lib`, loaded through `php/bootstrap.php` with relative `require_once`
  paths. `internal/phar` packages them into a PHAR.
- Reuse `runDeploymentCommand` for one-shot commands and
  `openDeploymentSession` for interactive rollouts.
- The PHAR is sent first on stdin; secrets follow on stdin, never in command
  arguments.
- Diagnostics go to stderr, command output to stdout.
- The remote PHP needs the `phar` extension and a writable temporary directory.

## Initialization

- Validate `--init-config` before any remote inspection or write.
- Keep initialization idempotent and preserve an existing `APP_SECRET`.
