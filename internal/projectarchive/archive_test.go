package projectarchive

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/sqlshell"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func localFileRoots(root string) FileRoots {
	return FileRoots{public: filepath.Join(root, "public"), private: filepath.Join(root, "files")}
}

// testMetadata is a minimal valid metadata.json.
const testMetadata = `{"format_version": 1, "created_at": "2026-08-11T12:00:00Z", "source": {"shopware_version": "6.7.1.0", "database": {"vendor": "mysql", "version": "8.4.6"}}}`

// testDump is the database dump of test archives.
const testDump = "SELECT 1;"

// testDatabaseSource is the source database fakeDumper reports.
var testDatabaseSource = DatabaseSource{Vendor: "mysql", Version: "8.4.6"}

// fakeDumper writes testDump instead of dumping a database.
type fakeDumper struct{}

func (fakeDumper) Dump(_ context.Context, output string, _ Components) (DatabaseSource, error) {
	return testDatabaseSource, os.WriteFile(output, []byte(testDump), 0o600)
}

// writeImportArchive writes an archive with a database dump and the given
// public and private files, a nil map leaves the component out.
func writeImportArchive(t *testing.T, publicFiles, privateFiles map[string]string) string {
	t.Helper()
	entries := map[string]string{metadataEntry: testMetadata, databaseEntry: testDump}
	if publicFiles != nil {
		entries[publicFilesEntry] = testPayload(t, publicFiles)
	}
	if privateFiles != nil {
		entries[privateFilesEntry] = testPayload(t, privateFiles)
	}

	archive := filepath.Join(t.TempDir(), "archive.tar.gz")
	writeTestArchive(t, archive, entries)

	return archive
}

// testExportOptions exports the components of the local project to output.
func testExportOptions(project, output string, components Components) ExportOptions {
	return ExportOptions{
		Output:          output,
		Components:      components,
		Environment:     executor.NewLocal(project),
		FileRoots:       localFileRoots(project),
		ShopwareVersion: "6.7.1.0",
		Database:        fakeDumper{},
	}
}

// testPayload returns the content of a file component payload holding files.
func testPayload(t *testing.T, files map[string]string) string {
	t.Helper()
	payload := filepath.Join(t.TempDir(), "payload.tar.gz")
	writeTestArchive(t, payload, files)
	content, err := os.ReadFile(payload)
	require.NoError(t, err)

	return string(content)
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, want, info.Mode().Perm(), path)
}

// importArchive inspects the archive and imports it into the local project.
func importArchive(t *testing.T, archive, project string, database sqlshell.Execer) error {
	t.Helper()
	contents, err := Inspect(archive)
	require.NoError(t, err)

	return Import(t.Context(), ImportOptions{
		Archive:     archive,
		Contents:    contents,
		Environment: executor.NewLocal(project),
		FileRoots:   localFileRoots(project),
		OpenDatabase: func(context.Context) (sqlshell.Execer, func(), error) {
			return database, func() {}, nil
		},
	})
}

// dirNames returns the names of the entries of a directory.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	return names
}

// sharedDir links project/<name> to shared/<name>, as SSH deployments do.
func sharedDir(t *testing.T, root, name string) {
	t.Helper()
	target := filepath.Join(root, "shared", name)
	require.NoError(t, os.MkdirAll(target, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, "project", name)), 0o755))
	require.NoError(t, os.Symlink(target, filepath.Join(root, "project", name)))
}

func TestExportImportFilesRoundTrip(t *testing.T) {
	source := t.TempDir()
	sharedDir(t, source, "public/media")
	writeFile(t, filepath.Join(source, "shared/public/media/a/logo.png"), "logo")
	writeFile(t, filepath.Join(source, "project/public/thumbnail/a/logo_400x400.png"), "thumb")
	writeFile(t, filepath.Join(source, "project/public/theme/all.css"), "not exported")
	writeFile(t, filepath.Join(source, "project/files/documents/invoice.pdf"), "invoice")

	// Named like a payload entry, which must not clash with the staged one.
	archive := filepath.Join(t.TempDir(), privateFilesEntry)
	require.NoError(t, Export(t.Context(), testExportOptions(filepath.Join(source, "project"), archive, AllFiles)))

	info, err := os.Stat(archive)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "archive may contain sensitive data")

	contents, err := Inspect(archive)
	require.NoError(t, err)
	assert.Equal(t, AllFiles, contents.Components)
	assert.Equal(t, FormatVersion, contents.Metadata.FormatVersion)
	assert.Equal(t, "6.7.1.0", contents.Metadata.Source.ShopwareVersion)
	assert.Equal(t, testDatabaseSource, contents.Metadata.Source.Database)

	target := t.TempDir()
	sharedDir(t, target, "public/media")
	sharedDir(t, target, "public/thumbnail")
	sharedDir(t, target, "files")
	writeFile(t, filepath.Join(target, "shared/public/media/stale.png"), "stale")
	writeFile(t, filepath.Join(target, "shared/public/media", stagingPrefix+"interrupted/a/logo.png"), "stale")
	writeFile(t, filepath.Join(target, "shared/files/.hidden"), "stale")
	writeFile(t, filepath.Join(target, "project/public/theme/all.css"), "kept")

	// SSH deployments seal the release, only the shared directories are writable.
	sealed := filepath.Join(target, "project/public")
	require.NoError(t, os.Chmod(sealed, 0o555))
	t.Cleanup(func() { _ = os.Chmod(sealed, 0o755) })

	require.NoError(t, importArchive(t, archive, filepath.Join(target, "project"), noopExecer{}))

	assert.FileExists(t, filepath.Join(target, "shared/public/media/a/logo.png"))
	assert.FileExists(t, filepath.Join(target, "shared/public/thumbnail/a/logo_400x400.png"))
	assert.FileExists(t, filepath.Join(target, "shared/files/documents/invoice.pdf"))
	assert.NoFileExists(t, filepath.Join(target, "shared/public/media/stale.png"))
	assert.NoFileExists(t, filepath.Join(target, "shared/files/.hidden"))
	assert.FileExists(t, filepath.Join(target, "project/public/theme/all.css"))
	stagingDirs, err := filepath.Glob(filepath.Join(target, "shared/public/media", stagingPrefix+"*"))
	require.NoError(t, err)
	assert.Empty(t, stagingDirs, "staging directories, also of an interrupted import, must be removed")

	link, err := os.Lstat(filepath.Join(target, "project/public/media"))
	require.NoError(t, err)
	assert.NotZero(t, link.Mode()&os.ModeSymlink, "shared directory symlink must survive the import")
}

func TestExportSkipsMissingDirectories(t *testing.T) {
	// A sealed release without media, thumbnails or a private filesystem.
	project := t.TempDir()
	public := filepath.Join(project, "public")
	require.NoError(t, os.MkdirAll(public, 0o555))
	t.Cleanup(func() { _ = os.Chmod(public, 0o755) })

	archive := filepath.Join(t.TempDir(), "archive.tar.gz")
	require.NoError(t, Export(t.Context(), testExportOptions(project, archive, AllFiles)))

	assert.NoDirExists(t, filepath.Join(project, "files"), "export must not write to the source")

	contents, err := Inspect(archive)
	require.NoError(t, err)
	assert.Equal(t, AllFiles, contents.Components)
}

func TestExportRefusesExistingOutput(t *testing.T) {
	project := t.TempDir()
	writeFile(t, filepath.Join(project, "files/documents/invoice.pdf"), "invoice")

	outputDir := t.TempDir()
	output := filepath.Join(outputDir, "archive.tar.gz")
	writeFile(t, output, "previous export")

	err := Export(t.Context(), testExportOptions(project, output, Components{PrivateFiles: true}))
	require.ErrorContains(t, err, "already exists")

	leftovers, err := os.ReadDir(outputDir)
	require.NoError(t, err)
	assert.Len(t, leftovers, 1, "only the existing output may remain")
	content, err := os.ReadFile(output)
	require.NoError(t, err)
	assert.Equal(t, "previous export", string(content))
}

func TestExportToleratesFilesChangedByGNUTar(t *testing.T) {
	cases := []struct {
		name    string
		version string
		wantErr bool
	}{
		// GNU tar exits 1 when files change while archiving, but the archive is valid.
		{name: "GNU tar", version: "tar (GNU tar) 1.35"},
		// Other tars use exit code 1 for real errors and broken archives.
		{name: "bsdtar", version: "bsdtar 3.5.3 - libarchive 3.7.4", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin := t.TempDir()
			fakeTar := "#!/bin/sh\n" +
				"if [ \"$1\" = --version ]; then echo '" + tc.version + "'; exit 0; fi\n" +
				"dd if=/dev/zero bs=1024 count=1 2>/dev/null\n" +
				"echo 'tar: media/a: file changed as we read it' >&2\n" +
				"exit 1\n"
			require.NoError(t, os.WriteFile(filepath.Join(bin, "tar"), []byte(fakeTar), 0o755))
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

			project := t.TempDir()
			writeFile(t, filepath.Join(project, "public/media/a/logo.png"), "logo")

			outputDir := t.TempDir()
			err := Export(t.Context(), testExportOptions(project, filepath.Join(outputDir, "archive.tar.gz"), Components{PublicFiles: true}))
			if !tc.wantErr {
				assert.NoError(t, err)
				return
			}
			assert.Error(t, err)
			// Neither a partial archive nor the staging directory may remain.
			leftovers, err := os.ReadDir(outputDir)
			require.NoError(t, err)
			assert.Empty(t, leftovers)
		})
	}
}

// noopExecer accepts every statement of a database import.
type noopExecer struct{}

func (noopExecer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return driver.RowsAffected(0), nil
}

func TestImportEmptiesFilesMissingFromArchive(t *testing.T) {
	archive := writeImportArchive(t, nil, nil)

	project := t.TempDir()
	writeFile(t, filepath.Join(project, "public/media/a/stale.png"), "stale")
	writeFile(t, filepath.Join(project, "public/thumbnail/a/stale_400x400.png"), "stale")
	writeFile(t, filepath.Join(project, "public/theme/all.css"), "kept")
	writeFile(t, filepath.Join(project, "files/documents/invoice.pdf"), "stale")

	require.NoError(t, importArchive(t, archive, project, noopExecer{}))

	assert.NoDirExists(t, filepath.Join(project, "public/media/a"))
	assert.NoDirExists(t, filepath.Join(project, "public/thumbnail/a"))
	assert.DirExists(t, filepath.Join(project, "public/media"))
	assert.FileExists(t, filepath.Join(project, "public/theme/all.css"))
	assert.NoFileExists(t, filepath.Join(project, "files/documents/invoice.pdf"))
}

func TestTargetFilePermissionsMatchImport(t *testing.T) {
	archive := writeImportArchive(t,
		map[string]string{"media/a/new.png": "new", "thumbnail/a/new.png": "new"},
		map[string]string{"documents/invoice.pdf": "invoice"})
	contents, err := Inspect(archive)
	require.NoError(t, err)

	// Media links to a shared directory, as in SSH deployments, and the web
	// server shares the group, so it is group-writable. Its existing file
	// sets the file mode, not the directory. There are no thumbnails yet.
	root := t.TempDir()
	sharedDir(t, root, "public/media")
	project := filepath.Join(root, "project")
	media := filepath.Join(root, "shared/public/media")
	writeFile(t, filepath.Join(media, "old.png"), "old")
	require.NoError(t, os.Chmod(filepath.Join(media, "old.png"), 0o660))
	require.NoError(t, os.Chmod(media, 0o775))
	// An empty readable directory, like a shared directory created by mkdir
	// for an SSH deployment.
	files := filepath.Join(project, "files")
	require.NoError(t, os.Mkdir(files, 0o775))
	require.NoError(t, os.Chmod(files, 0o775))

	permissions, err := TargetFilePermissions(t.Context(), executor.NewLocal(project), localFileRoots(project), contents.Components)
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(project, "public/thumbnail"), "the target must not be changed")
	// The files created to read the owner are removed.
	assert.Equal(t, []string{"old.png"}, dirNames(t, media))
	assert.Empty(t, dirNames(t, files))

	shown := make(map[string]FilePermissions, len(permissions))
	for _, p := range permissions {
		shown[filepath.Base(p.Path)] = p
	}
	require.Len(t, shown, 3)
	assert.True(t, shown["thumbnail"].New)
	assert.Equal(t, "public/thumbnail", shown["thumbnail"].DisplayPath())
	// The physical path of the shared directory, where the files are.
	assert.True(t, filepath.IsAbs(shown["media"].DisplayPath()))
	assert.Equal(t, "files", shown["files"].DisplayPath())
	for _, name := range []string{"media", "files"} {
		// Importing as the owner of the directories keeps it.
		assert.Equal(t, shown[name].DirectoryOwner, shown[name].Owner)
		assert.False(t, shown[name].OwnerMismatch())
	}

	require.NoError(t, importArchive(t, archive, project, noopExecer{}))

	// The import applies the shown modes. Public files take the mode of an
	// existing file and of the directory.
	assert.Equal(t, [2]string{"0775", "0660"}, [2]string{shown["media"].DirMode, shown["media"].FileMode})
	assertMode(t, filepath.Join(media, "a"), 0o775)
	assertMode(t, filepath.Join(media, "a/new.png"), 0o660)
	// Without an existing file, private files take the directory's mode
	// without execute bits. Owner and group keep their access, e.g. a web
	// server group, others get none.
	assert.Equal(t, [2]string{"0770", "0660"}, [2]string{shown["files"].DirMode, shown["files"].FileMode})
	assertMode(t, filepath.Join(files, "documents"), 0o770)
	assertMode(t, filepath.Join(files, "documents/invoice.pdf"), 0o660)
}

func TestFilePermissionsOwnerMismatch(t *testing.T) {
	directory := Owner{Names: "www-data:www-data", IDs: "33:33"}

	cases := []struct {
		name     string
		owner    Owner
		mode     string
		mismatch bool
	}{
		{name: "same user", owner: directory, mode: "0600"},
		{name: "same group, group-writable", owner: Owner{Names: "web:www-data", IDs: "1000:33"}, mode: "0660"},
		{name: "same group, read-only", owner: Owner{Names: "web:www-data", IDs: "1000:33"}, mode: "0640", mismatch: true},
		{name: "other group", owner: Owner{Names: "web:web", IDs: "1000:1000"}, mode: "0660", mismatch: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := FilePermissions{Owner: tc.owner, DirectoryOwner: directory, DirMode: "0770", FileMode: tc.mode}
			assert.Equal(t, tc.mismatch, p.OwnerMismatch())
		})
	}
}

func TestImportFailsBeforeDatabaseWhenFilesCannotBeRemoved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can remove every file")
	}

	archive := writeImportArchive(t, map[string]string{"media/a/new.png": "new"}, nil)

	// A subdirectory of another user, e.g. the web server, that the importing
	// user may not change.
	project := t.TempDir()
	writeFile(t, filepath.Join(project, "public/media/b/old.png"), "old")
	foreign := filepath.Join(project, "public/media/b")
	require.NoError(t, os.Chmod(foreign, 0o555))
	t.Cleanup(func() { _ = os.Chmod(foreign, 0o755) })

	err := importArchive(t, archive, project, failingExecer{})
	require.ErrorContains(t, err, "no permission to remove the existing contents")

	assert.FileExists(t, filepath.Join(project, "public/media/b/old.png"))
}

// failingExecer rejects every statement of a database import.
type failingExecer struct{}

func (failingExecer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("connection lost")
}

func TestImportKeepsFilesWhenDatabaseImportFails(t *testing.T) {
	archive := writeImportArchive(t, map[string]string{"media/a/new.png": "new"}, nil)

	project := t.TempDir()
	writeFile(t, filepath.Join(project, "public/media/a/old.png"), "old")
	writeFile(t, filepath.Join(project, "files/documents/invoice.pdf"), "old")

	err := importArchive(t, archive, project, failingExecer{})
	require.ErrorContains(t, err, "connection lost")

	assert.FileExists(t, filepath.Join(project, "public/media/a/old.png"))
	assert.NoFileExists(t, filepath.Join(project, "public/media/a/new.png"))
	assert.FileExists(t, filepath.Join(project, "files/documents/invoice.pdf"))
}

func TestInspectValidatesArchive(t *testing.T) {
	validMetadata := `{"format_version": 1, "created_at": "2026-08-11T12:00:00Z", "source": {"shopware_version": "6.7.1.0", "database": {"vendor": "mysql", "version": "8.4.6"}}, "unknown": true}`
	payload := testPayload(t, map[string]string{"media/a/new.png": strings.Repeat("new", 10000)})

	cases := []struct {
		name    string
		entries map[string]string
		wantErr string
	}{
		{name: "valid", entries: map[string]string{metadataEntry: validMetadata, databaseEntry: "SELECT 1;"}},
		// tar -C dir . writes entries like this, e.g. for hosted exports.
		{name: "dot-prefixed entries", entries: map[string]string{"./" + metadataEntry: validMetadata, "./" + databaseEntry: "SELECT 1;"}},
		{name: "missing metadata", entries: map[string]string{databaseEntry: "SELECT 1;"}, wantErr: "metadata.json is missing"},
		{name: "unknown format version", entries: map[string]string{metadataEntry: `{"format_version": 2}`, databaseEntry: ""}, wantErr: "unsupported format version 2"},
		{name: "missing required fields", entries: map[string]string{metadataEntry: `{"format_version": 1, "source": {"shopware_version": "6.7.1.0"}}`, databaseEntry: ""}, wantErr: "metadata.json is missing created_at, source.database.vendor, source.database.version"},
		{name: "two database payloads", entries: map[string]string{metadataEntry: validMetadata, databaseEntry: "", "database/@.json": "{}"}, wantErr: "both"},
		{name: "files without database", entries: map[string]string{metadataEntry: validMetadata, publicFilesEntry: payload}, wantErr: "database.sql is missing"},
		// The outer archive is intact, the payload ends in the middle.
		{name: "corrupt files payload", entries: map[string]string{metadataEntry: validMetadata, databaseEntry: "", publicFilesEntry: payload[:len(payload)/2]}, wantErr: "public.tar.gz is corrupt: unexpected EOF"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "archive.tar.gz")
			writeTestArchive(t, path, tc.entries)

			contents, err := Inspect(path)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, Components{}, contents.Components)
		})
	}
}

func writeTestArchive(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	file, err := os.Create(path)
	require.NoError(t, err)
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	for name, content := range entries {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}))
		_, err := tw.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	require.NoError(t, file.Close())
}

func TestParseFileRoots(t *testing.T) {
	// Notices with braces may precede the JSON.
	output := `Deprecated: Method {closure}() is deprecated
{
    "private": {
        "type": "local",
        "config": {"root": "%s"},
        "visibility": "private"
    },
    "public": {
        "type": "amazon-s3",
        "url": "https://cdn.example.com",
        "config": {"bucket": "media"}
    }
}`

	cases := []struct {
		name     string
		root     string
		needed   Components
		wantRoot string
		wantErr  string
	}{
		{name: "local filesystem", root: "/var/www/html/files", needed: Components{PrivateFiles: true}, wantRoot: "/var/www/html/files"},
		{name: "unsupported adapter", root: "/var/www/html/files", needed: Components{PublicFiles: true, PrivateFiles: true}, wantErr: "amazon-s3"},
		{name: "unresolved root", root: "%%env(PRIVATE_ROOT)%%", needed: Components{PrivateFiles: true}, wantErr: "unresolved"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			roots, err := parseFileRoots([]byte(fmt.Sprintf(output, tc.root)), tc.needed)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			// The unsupported public filesystem is fine, as it is not needed.
			assert.Equal(t, FileRoots{private: tc.wantRoot}, roots)
		})
	}
}

func TestParseShopwareVersion(t *testing.T) {
	version, err := parseShopwareVersion([]byte("Deprecated: something\n{\n    \"kernel.shopware_version\": \"6.7.1.0\"\n}\nDeprecated: {closure}\n"))
	require.NoError(t, err)
	assert.Equal(t, "6.7.1.0", version)

	_, err = parseShopwareVersion([]byte(`{"kernel.shopware_version": ""}`))
	assert.Error(t, err)
}
