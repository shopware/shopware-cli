package projectarchive

import (
	"context"
	"fmt"
	"io"
	"io/fs"

	"github.com/shopware/shopware-cli/internal/sqlshell"
	"github.com/shopware/shopware-cli/logging"
)

// incompleteHint is added to errors after the import started changing data.
const incompleteHint = "the import is incomplete (run the import again)"

// ImportOptions configures Import.
type ImportOptions struct {
	// Archive is the path of the archive to import.
	Archive string
	// Contents describes the archive, as returned by Inspect, which also
	// verified its payloads.
	Contents *Contents
	// Environment runs the file transfer commands.
	Environment Environment
	// FileRoots are the roots of all file components, as returned by
	// ResolveFileRoots for AllFiles: the import replaces or empties each.
	FileRoots FileRoots
	// OpenDatabase opens the connection that executes the SQL dump. It is only
	// called after the file checks, which can take a while, so an idle
	// connection does not exceed the server's wait_timeout.
	OpenDatabase func(context.Context) (sqlshell.Execer, func(), error)
}

// Import replaces the project's components with the archive's: the tables
// contained in the dump are recreated, and the media and thumbnail directories
// of the public filesystem and the whole private filesystem are replaced with
// the archived files. File components missing from the archive are emptied,
// as the imported database has no rows for them.
//
// The target directories are checked for write access first, so an unwritable
// target fails before the database is touched. The files are replaced after
// the database import; a failure while doing so leaves them incomplete.
func Import(ctx context.Context, opts ImportOptions) error {
	for _, fc := range fileComponents {
		if err := checkFiles(ctx, opts.Environment, opts.FileRoots, fc); err != nil {
			return fmt.Errorf("cannot replace %s files: %w", fc.name, err)
		}
	}

	if err := importDatabase(ctx, opts); err != nil {
		return err
	}

	err := walkArchive(opts.Archive, func(entry string, r io.Reader) error {
		for _, fc := range fileComponents {
			if entry != fc.entry {
				continue
			}
			logging.FromContext(ctx).Infof("Replacing %s files", fc.name)
			if err := replaceFiles(ctx, opts.Environment, opts.FileRoots, fc, r); err != nil {
				return fmt.Errorf("cannot replace %s files, %s: %w", fc.name, incompleteHint, err)
			}
		}

		return nil
	})
	if err != nil {
		return err
	}

	for _, fc := range fileComponents {
		if fc.selected(opts.Contents.Components) {
			continue
		}
		logging.FromContext(ctx).Infof("Removing %s files, as the imported database has no rows for them", fc.name)
		if err := replaceFiles(ctx, opts.Environment, opts.FileRoots, fc, nil); err != nil {
			return fmt.Errorf("cannot remove %s files, %s: %w", fc.name, incompleteHint, err)
		}
	}

	return nil
}

// importDatabase executes the archived SQL dump.
func importDatabase(ctx context.Context, opts ImportOptions) error {
	return walkArchive(opts.Archive, func(entry string, r io.Reader) error {
		if entry != databaseEntry {
			return nil
		}
		db, closeDB, err := opts.OpenDatabase(ctx)
		if err != nil {
			return err
		}
		defer closeDB()

		logging.FromContext(ctx).Infof("Importing database")
		if _, err := sqlshell.ExecuteStream(ctx, db, r, nil); err != nil {
			return fmt.Errorf("cannot import database, %s: %w", incompleteHint, err)
		}

		// The file payloads behind the dump are applied in a second walk.
		return fs.SkipAll
	})
}
