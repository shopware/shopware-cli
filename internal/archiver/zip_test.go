package archiver

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cancellingZipReader struct {
	reader io.ReadCloser
	cancel context.CancelFunc
}

func (r *cancellingZipReader) Read(p []byte) (int, error) {
	if len(p) > 128 {
		p = p[:128]
	}
	n, err := r.reader.Read(p)
	r.cancel()
	return n, err
}

func (r *cancellingZipReader) Close() error { return r.reader.Close() }

func TestUnzipStopsDuringEntry(t *testing.T) {
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	f, err := w.Create("large.txt")
	require.NoError(t, err)
	_, err = f.Write(bytes.Repeat([]byte("content"), 10000))
	require.NoError(t, err)
	require.NoError(t, w.Close())

	r, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.RegisterDecompressor(zip.Deflate, func(source io.Reader) io.ReadCloser {
		return &cancellingZipReader{reader: flate.NewReader(source), cancel: cancel}
	})

	err = Unzip(ctx, r, t.TempDir())
	assert.ErrorIs(t, err, context.Canceled)
}

func TestUnzipDoesNotWriteAfterCancellation(t *testing.T) {
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	file, err := w.Create("file.txt")
	require.NoError(t, err)
	_, err = file.Write([]byte("contents"))
	require.NoError(t, err)
	require.NoError(t, w.Close())

	r, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	dest := t.TempDir()
	assert.ErrorIs(t, Unzip(ctx, r, dest), context.Canceled)
	assert.NoFileExists(t, filepath.Join(dest, "file.txt"))
}

func TestCreateZip(t *testing.T) {
	t.Run("creates valid zip file", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create source directory with files
		sourceDir := filepath.Join(tmpDir, "source")
		require.NoError(t, os.MkdirAll(filepath.Join(sourceDir, "subdir"), 0755))
		require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "file1.txt"), []byte("content1"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "subdir", "file2.txt"), []byte("content2"), 0644))

		zipPath := filepath.Join(tmpDir, "test.zip")
		err := CreateZip(sourceDir, zipPath)
		require.NoError(t, err)

		// Verify zip file exists
		assert.FileExists(t, zipPath)

		// Verify zip content
		zipReader, err := zip.OpenReader(zipPath)
		require.NoError(t, err)
		t.Cleanup(func() {
			assert.NoError(t, zipReader.Close())
		})

		fileNames := make([]string, 0)
		for _, f := range zipReader.File {
			fileNames = append(fileNames, f.Name)
		}

		assert.Contains(t, fileNames, "file1.txt")
		assert.Contains(t, fileNames, filepath.Join("subdir", "file2.txt"))
	})

	t.Run("handles empty directory", func(t *testing.T) {
		tmpDir := t.TempDir()

		sourceDir := filepath.Join(tmpDir, "empty")
		require.NoError(t, os.MkdirAll(sourceDir, 0755))

		zipPath := filepath.Join(tmpDir, "empty.zip")
		err := CreateZip(sourceDir, zipPath)
		require.NoError(t, err)

		assert.FileExists(t, zipPath)
	})
}

func TestUnzip(t *testing.T) {
	t.Run("extracts files correctly", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create a zip file in memory
		buf := new(bytes.Buffer)
		zipWriter := zip.NewWriter(buf)

		// Add files to zip
		files := map[string]string{
			"file1.txt":        "content1",
			"subdir/file2.txt": "content2",
		}

		for name, content := range files {
			w, err := zipWriter.Create(name)
			require.NoError(t, err)
			_, err = w.Write([]byte(content))
			require.NoError(t, err)
		}
		require.NoError(t, zipWriter.Close())

		// Create zip reader
		zipReader, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		require.NoError(t, err)

		// Extract
		destDir := filepath.Join(tmpDir, "extracted")
		require.NoError(t, os.MkdirAll(destDir, 0755))
		err = Unzip(t.Context(), zipReader, destDir)
		require.NoError(t, err)

		// Verify extracted files
		content1, err := os.ReadFile(filepath.Join(destDir, "file1.txt"))
		require.NoError(t, err)
		assert.Equal(t, "content1", string(content1))

		content2, err := os.ReadFile(filepath.Join(destDir, "subdir", "file2.txt"))
		require.NoError(t, err)
		assert.Equal(t, "content2", string(content2))
	})

	t.Run("rejects zip slip attack", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create a malicious zip with path traversal
		buf := new(bytes.Buffer)
		zipWriter := zip.NewWriter(buf)

		// Try to write outside the destination directory
		w, err := zipWriter.Create("../../../etc/passwd")
		require.NoError(t, err)
		_, err = w.Write([]byte("malicious content"))
		require.NoError(t, err)
		require.NoError(t, zipWriter.Close())

		zipReader, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		require.NoError(t, err)

		destDir := filepath.Join(tmpDir, "extracted")
		require.NoError(t, os.MkdirAll(destDir, 0755))

		err = Unzip(t.Context(), zipReader, destDir)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "illegal file path")
	})
}

func TestAddZipFiles(t *testing.T) {
	t.Run("adds files recursively", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create source structure
		sourceDir := filepath.Join(tmpDir, "source")
		require.NoError(t, os.MkdirAll(filepath.Join(sourceDir, "a", "b"), 0755))
		require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "root.txt"), []byte("root"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "a", "level1.txt"), []byte("level1"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "a", "b", "level2.txt"), []byte("level2"), 0644))

		// Create zip
		buf := new(bytes.Buffer)
		zipWriter := zip.NewWriter(buf)

		err := AddZipFiles(zipWriter, sourceDir, "prefix")
		require.NoError(t, err)
		require.NoError(t, zipWriter.Close())

		// Verify
		zipReader, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		require.NoError(t, err)

		fileNames := make([]string, 0)
		for _, f := range zipReader.File {
			fileNames = append(fileNames, f.Name)
		}

		assert.Contains(t, fileNames, filepath.Join("prefix", "root.txt"))
		assert.Contains(t, fileNames, filepath.Join("prefix", "a", "level1.txt"))
		assert.Contains(t, fileNames, filepath.Join("prefix", "a", "b", "level2.txt"))
	})
}

func TestZipOmitsLinksAndDevelopmentFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "regular"), []byte("ok"), 0o600))
	require.NoError(t, os.Symlink("regular", filepath.Join(root, "alias")))
	for _, name := range []string{".git", ".direnv", ".devenv"} {
		require.NoError(t, os.Mkdir(filepath.Join(root, name), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, name, "local"), nil, 0o600))
	}
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	require.NoError(t, AddZipFiles(writer, root, ""))
	require.NoError(t, writer.Close())
	reader, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)
	require.Len(t, reader.File, 1)
	assert.Equal(t, "regular", reader.File[0].Name)
}
