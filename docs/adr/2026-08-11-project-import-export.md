---
title: Project import and export
status: In progress
tags: [project import, project export, mysql, database]
---

## Context

`project dump` creates a SQL database dump, with optional gzip or zstd
compression and support for Shopware-specific cleaning and anonymization.

Transferable shop data can include three components: the database, public files,
and private files. Shopware CLI should interoperate with Shopware hosting: data
produced by the CLI should be restorable in hosted environments, and data
exported from hosted environments should be restorable elsewhere.

A SQL dump is not enough for that. Files and a declared package layout are also
required.

## Decision

`project dump` stays as it is: a database-only SQL stream to `dump.sql` or
stdout, with optional gzip or zstd wrapping.

Portable shop-data packages are a new pair of commands:

- `project export` writes a tar archive.
- `project import` reads that tar archive.

Until both commands are ready to be released, they are only compiled with the
`importexport` build tag, so they can be tested together before they go live.

An archive has three components: database, public files, and private files.
The database is always included. Public and private files can be skipped on
export (`--skip-public-files`, `--skip-private-files`), which also excludes
their database rows, so the archive stays consistent. `project import` applies
every component and has no skip flags, as importing only a part of a consistent
archive leaves database rows and files out of sync.

Files without the database are not supported. Their paths are stored in the
database, so they only fit a target whose database already matches the source,
which the CLI cannot verify. Importing them into any other shop would replace
its files and break its media.

The archive is the interchange unit. Its layout should match the format expected
by Shopware hosting where applicable and practical, so a CLI export can be
accepted by a future hosted import without conversion, and a hosted export can
be imported by the CLI.

These compatibility requirements define the interchange contract. They do not
require Shopware CLI to clone PaaS/SaaS internals.

This workflow is for transferring shop data. Production backup, disaster
recovery, and platform snapshot lifecycle remain separate concerns.

### Archive

`project export` writes one tar (optionally wrapped with gzip or zstd). Inside:

```text
metadata.json
database.sql          # SQL dump
database/             # complete, opaque MySQL Shell dump
  ...
public.tar.gz         # optional
private.tar.gz        # optional
```

Components are detected from those fixed names. `metadata.json` does not repeat
paths or backup types.

`database.sql` and `database/` are alternatives. If both are present, import
fails. A missing `public.tar.gz` or `private.tar.gz` means that filesystem is
not in the package.

The first CLI export writes `database.sql` using the existing SQL dumper,
including `--clean` / `--anonymize` and `ConfigDump` rewrite, where, ignore, and
no-data rules. The CLI will not produce MySQL Shell dumps in the first
implementation.

`project import` consumes the tar and picks the database payload from the
layout:

- `database.sql` — applied to the project database.
- `database/` — loaded as MySQL Shell left it. Any directory that MySQL Shell's
  load utility can consume (`util.dumpInstance` or `util.dumpSchemas` output) is
  accepted. The CLI does not re-encode MySQL Shell internals.

Public and private files are optional tar archives of the corresponding Shopware
filesystems, not of the project source tree. Export includes a filesystem unless
that component is intentionally excluded. Import applies `public.tar.gz` and
`private.tar.gz` when they are present. A missing file is valid and is not an
error. When they are applied, export reads them and import
writes them through the project's existing Flysystem configuration in
`config/packages` (`shopware.filesystem.public` and
`shopware.filesystem.private`). Only the `local` and `amazon-s3` adapters are
supported. Any other adapter is rejected with a clear error.

From the public filesystem, only `media/` and `thumbnail/` are part of an
archive. Other public files, such as the compiled theme, bundles, or the
project's `index.php` when the public root is the project's `public/` directory,
are neither exported nor touched on import; other entries of `public.tar.gz` are
ignored. The private filesystem is transferred as a whole. When an archive has
no files of a filesystem, import empties these directories, as the imported
database has no rows for their files.

`--anonymize` and `ConfigDump` rules apply only to the SQL dumper. They do not
sanitize public or private files. File components are transferred as stored.
Private files can include invoices, documents, and other sensitive shop data;
that is expected and must be documented.

The above documented archive format is not part of the shopware-cli's public
interface and only intended to be consumed by the CLI's import command.
It may change with future versions while the import command stays backwards
compatible where possible.

### Why files are nested archives

Public and private files are stored as inner archives instead of as entries of
the outer tar:

- Each component is one self-contained file. It can be produced, stored,
  transferred and consumed on its own and in parallel, e.g. by separate hosting
  workers or as separate objects in S3-compatible object storage.
- Object storage needs no local staging. A tar entry needs its size before its
  content, and neither a database dump nor a compressed file archive knows its
  size before it is complete. Object storage accepts uploads of unknown size
  (multipart uploads), so a hosted export can write each component as an object
  first and stream the outer tar afterwards from objects of known size. Shops
  whose filesystems use S3 then need no local disk for their files, which hosted
  workers may lack.
- Import hands each component to its consumer as it is: the dump to the
  database and each file archive to the filesystem it replaces, without sorting
  the entries of one large tar by path. Both filesystems can contain the same
  paths, like `media/`, so a flat layout would need prefixes anyway.
- Files are compressed once, where they are read.

This has trade-offs:

- The CLI writes the archive to the local filesystem. It stages the components
  next to the output before it writes the outer tar, which needs free space for
  about twice the size of the archive.
- The payloads are already compressed, so compressing the outer tar again gains
  little. Without outer compression, readers can skip payloads instead of
  decompressing them, e.g. to read `metadata.json`.

### Import safety

Import replaces the selected target components. That includes shop credentials
in the database, such as the admin password. It must not do this quietly.

Before any write, `project import` prints what it is about to apply: the
archive, `source`, the target environment, and each selected component.
`--dry-run` does that inspection and print, then exits without writing.

Interactive imports then ask for confirmation, defaulting to "No". `--force`
skips the confirmation and is required without an interactive terminal or with
`--no-interaction`, so unattended imports authorize the replacement explicitly.

Before it writes anything, import verifies the archive by reading every payload
completely and checks that it can remove the contents of the target directories.
A corrupt archive or an unwritable target then fails before anything is
replaced. Import then replaces the database and afterwards the files of each
filesystem: it removes the existing contents of these directories and writes the
archived ones in their place. A failure while the files are replaced leaves them
incomplete, and the import has to be run again.

Import does not stage the files next to the existing ones to swap them in
afterwards. That would need space for a second copy of the files on the target,
and object storage like S3 has no rename to swap directories with. Removing and
writing works the same way for both.

Import is a downtime operation: database and files disagree until it has
completed, and media or documents created while it runs may be lost or break,
which the summary warns about.

Import only writes the selected package components. Follow-up work on the
running shop is out of scope and must be triggered by the user: Elasticsearch or
OpenSearch indexing, cache warmup, message queue catch-up, theme compile, and
similar.

### metadata.json

`metadata.json` describes the package, not the file layout. Required fields for
`format_version` 1:

- `format_version` (integer, currently `1`)
- `created_at` (RFC 3339 timestamp)
- `source` (`shopware_version`, `database.vendor` and `database.version`)

```json
{
  "format_version": 1,
  "created_at": "2026-08-11T12:00:00Z",
  "source": {
    "shopware_version": "6.7.1.0",
    "database": {
      "vendor": "mysql",
      "version": "8.4.6"
    }
  }
}
```

Validation rules:

- Import rejects a missing `metadata.json`, an unknown `format_version` or a
  missing required field with a clear error. It does not attempt partial
  interpretation.
- Import ignores unknown fields (forward compatible).
- The archive must contain `database.sql` or `database/`. `public.tar.gz` and
  `private.tar.gz` are optional.
- If both `database.sql` and `database/` are present, import fails.

Field names and additional hosting-specific metadata may still be aligned with
PaaS/SaaS before the first implementation. Adding fields is allowed; removing or
renaming a required `format_version` 1 field requires a new `format_version`.

### Compression and storage

Inner payloads may be compressed on their own (`public.tar.gz`,
`private.tar.gz`). The outer file is the tar that export writes and import
reads; gzip or zstd wrapping of that tar is optional.

The first implementation writes and reads that tar on the local filesystem.
Where the shop's public and private files themselves live is determined only by
the Flysystem adapters above.

## Consequences

- `project dump` remains the database-only SQL command. Existing scripts keep
  working.
- `project export` / `project import` are the portable shop-data commands.
- Import prints the planned apply, supports `--dry-run`, and asks for
  confirmation unless `--force` is set.
- Post-import shop tasks such as search indexing stay with the user.
- Public and private files travel with the database in one archive, using the
  project's Flysystem config (`local` and `amazon-s3` only).
- Hosted MySQL Shell dumps can be imported when they arrive in this package
  layout, without replacing the CLI SQL dumper.
- SQL-only restore of a raw `dump.sql` is not `project import`. That remains a
  separate concern.
- Work to align the package with Shopware PaaS/SaaS hosting is ongoing and
  supported by this ADR.
