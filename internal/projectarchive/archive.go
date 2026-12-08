// Package projectarchive writes and reads portable shop-data archives holding
// the database and the files of the public and private Shopware filesystems.
// The layout is described in docs/adr/2026-08-11-project-import-export.md.
package projectarchive

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/shopware/shopware-cli/internal/executor"
)

// FormatVersion is the metadata.json format_version written and accepted.
const FormatVersion = 1

// Fixed entry names of the archive layout.
const (
	metadataEntry     = "metadata.json"
	databaseEntry     = "database.sql"
	databaseDirEntry  = "database/"
	publicFilesEntry  = "public.tar.gz"
	privateFilesEntry = "private.tar.gz"
)

// Environment runs commands in the Shopware project an archive is exported
// from or imported into.
type Environment interface {
	ConsoleCommand(ctx context.Context, args ...string) *executor.Process
	Command(ctx context.Context, name string, args ...string) *executor.Process
}

// Components selects the file components of an archive. The database is part
// of every archive, as files without their database rows cannot be restored
// consistently.
type Components struct {
	PublicFiles  bool
	PrivateFiles bool
}

// AllFiles selects every file component.
var AllFiles = Components{PublicFiles: true, PrivateFiles: true}

// Metadata is the content of metadata.json.
type Metadata struct {
	FormatVersion int       `json:"format_version"`
	CreatedAt     time.Time `json:"created_at"`
	Source        Source    `json:"source"`
}

// missingFields returns the JSON names of the required fields the metadata
// lacks.
func (m Metadata) missingFields() []string {
	required := []struct {
		name    string
		missing bool
	}{
		{"created_at", m.CreatedAt.IsZero()},
		{"source.shopware_version", m.Source.ShopwareVersion == ""},
		{"source.database.vendor", m.Source.Database.Vendor == ""},
		{"source.database.version", m.Source.Database.Version == ""},
	}

	var missing []string
	for _, field := range required {
		if field.missing {
			missing = append(missing, field.name)
		}
	}

	return missing
}

// Source describes the shop an archive was exported from.
type Source struct {
	ShopwareVersion string         `json:"shopware_version"`
	Database        DatabaseSource `json:"database"`
}

// DatabaseSource describes the database server an archive was exported from.
type DatabaseSource struct {
	Vendor  string `json:"vendor"`
	Version string `json:"version"`
}

// Contents describes an archive: its metadata and the file components it
// holds besides the database.
type Contents struct {
	Metadata Metadata
	Components
}

// Inspect reads the metadata, detects the components of an archive and
// verifies them by reading them completely, without applying anything.
func Inspect(path string) (*Contents, error) {
	contents, err := inspect(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read archive %s: %w", path, err)
	}

	return contents, nil
}

func inspect(path string) (*Contents, error) {
	var contents Contents
	var hasMetadata, hasDatabase, hasDatabaseDir bool

	err := walkArchive(path, func(name string, r io.Reader) error {
		switch {
		case name == metadataEntry:
			if err := json.NewDecoder(r).Decode(&contents.Metadata); err != nil {
				return fmt.Errorf("cannot parse %s: %w", metadataEntry, err)
			}
			hasMetadata = true
		case name == databaseEntry:
			hasDatabase = true
		case strings.HasPrefix(name, databaseDirEntry):
			hasDatabaseDir = true
		case name == publicFilesEntry:
			contents.PublicFiles = true
			return verifyFiles(name, r)
		case name == privateFilesEntry:
			contents.PrivateFiles = true
			return verifyFiles(name, r)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	missing := contents.Metadata.missingFields()
	switch {
	case !hasMetadata:
		return nil, fmt.Errorf("%s is missing", metadataEntry)
	case contents.Metadata.FormatVersion != FormatVersion:
		return nil, fmt.Errorf("unsupported format version %d", contents.Metadata.FormatVersion)
	case len(missing) > 0:
		return nil, fmt.Errorf("%s is missing %s", metadataEntry, strings.Join(missing, ", "))
	case hasDatabase && hasDatabaseDir:
		return nil, fmt.Errorf("it contains both %s and %s", databaseEntry, databaseDirEntry)
	case hasDatabaseDir:
		return nil, fmt.Errorf("MySQL Shell dumps in %s are not supported yet", databaseDirEntry)
	case !hasDatabase:
		return nil, fmt.Errorf("%s is missing", databaseEntry)
	}

	return &contents, nil
}

// verifyFiles reads a file component completely, so a corrupt one is rejected
// before an import replaces anything.
func verifyFiles(name string, r io.Reader) error {
	if err := readFiles(r); err != nil {
		return fmt.Errorf("%s is corrupt: %w", name, err)
	}

	return nil
}

func readFiles(r io.Reader) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	// Stop after the first member, so zero padding behind it is not
	// mistaken for another one.
	gz.Multistream(false)

	tr := tar.NewReader(gz)
	for {
		if _, err := tr.Next(); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return err
		}
	}

	// gzip verifies its checksum only at the end of the stream, which may
	// follow the end of the tar.
	_, err = io.Copy(io.Discard, gz)

	return err
}

// walkArchive calls fn for every regular file of the outer tar.gz archive.
// Names are normalized without "./". fn returns fs.SkipAll to stop the walk
// without reading the remaining entries.
func walkArchive(path string, fn func(name string, r io.Reader) error) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()

	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}

		if header.Typeflag != tar.TypeReg {
			continue
		}

		err = fn(strings.TrimPrefix(header.Name, "./"), tr)
		if errors.Is(err, fs.SkipAll) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// SameShopwareMinor reports whether two Shopware versions share their major
// and minor version, e.g. 6.7.1 for 6.7.1.0 and 6.7.1.2. Database migrations
// differ between minor versions.
func SameShopwareMinor(a, b string) bool {
	return shopwareMinor(a) == shopwareMinor(b)
}

func shopwareMinor(version string) string {
	parts := strings.SplitN(version, ".", 4)

	return strings.Join(parts[:min(len(parts), 3)], ".")
}
