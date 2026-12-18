---
name: shopware-cli-deployment
description: Use when configuring, troubleshooting or verifying Shopware CLI SSH deployments, including separate login, deployment and PHP users, shared permissions, rollouts, rollbacks and pruning.
---

# Shopware CLI SSH deployment

## Identify the target before connecting

1. Check `shopware-cli project --help` for `deploy`, then check
   `shopware-cli project deploy --help` for the available operations. If
   `deploy` is missing, check the CLI version and build. The experimental
   commands require the `deployment` build tag.
2. Read the selected environment in `.config/shopware-project.yml` or the
   project's existing config, including overrides. Identify each host, its
   active symlink (`directory`), the deployment root (its parent) and the
   migration host. Pass the intended environment explicitly with `-e`.
   Replace `production` in the examples with that environment.
3. For advice or diagnosis, start with local configuration and the reported
   error. Use remote checks only within the user's authorized scope. If the
   target is ambiguous, clarify it before connecting.

**Guide the user through production changes by default.** Before acting on
their behalf, explain the exact command, affected hosts and risks, and require
explicit authorization for that change. A wrong permission change can expose
shared secrets or take the shop offline. `deploy init` writes configuration,
rollout and rollback can switch live traffic, and prune deletes releases and
logs. Non-interactive runs can skip confirmation. Never use these operations
as connectivity tests.

## Check which account needs access

Use the simplest configuration that matches the actual server accounts.
When one user handles login, deployment and PHP, omit both `become_user` and
`http_user`. For separate accounts, compare the configuration with this example.

```yaml
environments:
  production:
    type: ssh
    ssh:
      host: shop.example.com
      user: ci
      become_user: deploy
      http_user: www-data
      directory: /srv/shop/current
```

- `user` logs in over SSH. Without `become_user`, it also runs deployments.
- `become_user` owns releases and runs the Deployment Helper and hooks. If
  login succeeds but sudo fails, ask the administrator to verify that the
  login can run the configured PHP command via `sudo -n -H -u deploy` without
  a password. Check access to existing deployment files before switching users.
- `http_user` must match the PHP worker. If lookup fails, have the operator
  verify the worker's identity on that host with `id -u www-data`, substituting
  the configured user. Use a new release name when changing the PHP user.
  Review obsolete grants with the operator when retiring an account.

Check overrides under `ssh.hosts` for all three settings. On shared storage,
compare numeric user IDs across hosts and account for each ID in the ACLs.

## Diagnose permission failures

- **Missing `setfacl` or unsupported ACLs.** For separate deployment and PHP
  users, ask the operator to check `command -v setfacl` as the deployment user
  and confirm POSIX ACL support on the deployment filesystem. Managed hosts may
  already provide the tools, enable them through support, or disallow ACLs
  entirely. Ask the provider what is supported before suggesting package
  installation. If ACLs are unavailable, explain that this split requires them.
  Only suggest a single account if PHP and deployment can run as that user.
- **PHP cannot read configuration or write media.** Inspect the failing path
  and its parents with the operator. Use `getfacl` where available to check
  effective permissions without printing file contents. PHP needs traversal
  through parent directories, read access to code and shared files such as
  `.env.local`, and write access to runtime cache and shared directories.
  The deployment user must be able to set ACLs on the shared roots and files.
  Rollouts update shared directory roots and set default ACLs for new content.
  Have the owner address missing access on existing descendants.
- **Prune reports an inaccessible cache.** Check the reported directory for
  restrictive permissions from PHP or a plugin. Ask its owner to restore
  read, write and traversal for the deployment user there. Preview cleanup
  again before deleting anything.

## Verify initialization and activation

For first-time setup, guide the operator through
`shopware-cli project deploy init -e production` and review its remaining
setup steps. For a host group, confirm that every host sees the same shared
runtime configuration without displaying its contents.

Before activation, compare the rollout or rollback preflight with the intended
environment, hosts, users, paths and release. Stop on a mismatch. The preview
uses local configuration and cannot prove remote access.

After an authorized rollout or rollback, run
`shopware-cli project deploy list -e production --format json`. Check the
exit status and compare the active deployment on every expected host with
the requested reference. If hosts disagree or output is partial, report
which hosts changed and stop before retrying or pruning. Verify application
health separately using the project's existing smoke check.

For a failed rollout, inspect
`shopware-cli project deploy logs RELEASE -e production` with the actual
deployment reference. Redact secrets from helper output. These logs describe the
original helper run. Reactivating a release does not refresh them. For stale PHP
code with a separate runtime user, check the CacheTool integration for OPcache
resets.

For cleanup, preview `shopware-cli project deploy prune -e production --dry-run`
with the intended `--keep` value. Even `--keep 0` retains recently deactivated
releases for the greater of 120 seconds and the target PHP CLI's
`realpath_cache_ttl`. This timer cannot detect active workers. If requests
or cached paths outlive it, wait for workers to drain before cleanup.
