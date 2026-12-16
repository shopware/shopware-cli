package projectarchive

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/executor"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func localFileRoots(root string) FileRoots {
	return FileRoots{public: filepath.Join(root, "public"), private: filepath.Join(root, "files")}
}

// testDump is the database dump of test archives.
const testDump = "SELECT 1;"

// testDatabaseSource is the source database fakeDumper reports.
var testDatabaseSource = DatabaseSource{Vendor: "mysql", Version: "8.4.6"}

// fakeDumper writes testDump instead of dumping a database.
type fakeDumper struct{}

func (fakeDumper) Dump(_ context.Context, output string, _ Components) (DatabaseSource, error) {
	return testDatabaseSource, os.WriteFile(output, []byte(testDump), 0o600)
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

// sharedDir links project/<name> to shared/<name>, as SSH deployments do.
func sharedDir(t *testing.T, root, name string) {
	t.Helper()
	target := filepath.Join(root, "shared", name)
	require.NoError(t, os.MkdirAll(target, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, "project", name)), 0o755))
	require.NoError(t, os.Symlink(target, filepath.Join(root, "project", name)))
}

func TestExportWritesArchive(t *testing.T) {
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

	// The shared media directory is followed, other public files are left out.
	assert.ElementsMatch(t, []string{"media/a/logo.png", "thumbnail/a/logo_400x400.png"}, payloadFiles(t, archive, publicFilesEntry))
	assert.ElementsMatch(t, []string{"./documents/invoice.pdf"}, payloadFiles(t, archive, privateFilesEntry))
}

// payloadFiles returns the names of the regular files in a file component
// payload of the archive.
func payloadFiles(t *testing.T, archive, entry string) []string {
	t.Helper()
	var names []string
	require.NoError(t, walkArchive(archive, func(name string, r io.Reader) error {
		if name != entry {
			return nil
		}
		gz, err := gzip.NewReader(r)
		if err != nil {
			return err
		}
		tr := tar.NewReader(gz)
		for {
			header, err := tr.Next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			if header.Typeflag == tar.TypeReg {
				names = append(names, header.Name)
			}
		}
	}))

	return names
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
