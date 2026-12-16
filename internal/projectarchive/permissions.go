package projectarchive

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"strconv"
	"strings"
)

// probeNew marks a missing directory in the output of probeScript.
const probeNew = "new"

// groupWrite is the permission bit that lets the group change a file.
const groupWrite = 0o020

// Owner is a user and group, by name and by ID.
type Owner struct {
	// Names is "user:group", with IDs for users and groups without a name.
	Names string
	// IDs is "uid:gid".
	IDs string
}

func (o Owner) String() string {
	return o.Names
}

// FilePermissions describe the owner and modes that the imported files of a
// directory get, see TargetFilePermissions.
type FilePermissions struct {
	// Component names the file component, like "public".
	Component string
	// Private reports whether the files belong to the private filesystem,
	// whose files get no permissions for others.
	Private bool
	// Path is the physical directory, symlinks resolved.
	Path string
	// ProjectDir is the physical project directory of the environment.
	ProjectDir string
	// New reports a missing directory, which the import creates with the
	// default permissions. The fields below are empty then.
	New bool
	// Owner is the owner of the imported files, DirectoryOwner the one of the
	// directory.
	Owner, DirectoryOwner Owner
	// DirMode and FileMode are the octal modes of the imported directories and
	// files, like "0775".
	DirMode, FileMode string
	// ACL reports that the directory has ACLs, which apply in addition to the
	// modes.
	ACL bool
}

// DisplayPath returns the path relative to the project directory when it is
// below it, otherwise the physical path.
func (p FilePermissions) DisplayPath() string {
	if relative, ok := strings.CutPrefix(p.Path, p.ProjectDir+"/"); ok {
		return relative
	}

	return p.Path
}

// OwnerMismatch reports whether the owner of the directory, e.g. the web
// server, may not be able to change the imported files: they belong to
// another user, and to another group or are not group-writable.
func (p FilePermissions) OwnerMismatch() bool {
	if p.New {
		return false
	}

	uid, gid, _ := strings.Cut(p.Owner.IDs, ":")
	directoryUID, directoryGID, _ := strings.Cut(p.DirectoryOwner.IDs, ":")
	if uid == directoryUID {
		return false
	}

	return gid != directoryGID || !groupWritable(p.DirMode) || !groupWritable(p.FileMode)
}

func groupWritable(mode string) bool {
	bits, err := strconv.ParseUint(mode, 8, 32)

	return err == nil && bits&groupWrite != 0
}

// TargetFilePermissions returns the owner and modes that the files of the
// archived file components get in the target, as Import applies them. It
// changes nothing but a file it creates and removes to read the owner of new
// files, see probeScript. Components emptied by an import get no files and are
// left out.
func TargetFilePermissions(ctx context.Context, env Environment, roots FileRoots, archived Components) ([]FilePermissions, error) {
	var permissions []FilePermissions

	for _, fc := range fileComponents {
		if !fc.selected(archived) {
			continue
		}

		root, err := roots.root(fc)
		if err != nil {
			return nil, err
		}

		var output bytes.Buffer
		if _, err := runScript(ctx, env, probeScript, append([]string{root, fc.stripMode}, fc.dirs...), nil, &output); err != nil {
			return nil, fmt.Errorf("cannot read the permissions of the %s files: %w", fc.name, err)
		}

		for line := range strings.Lines(output.String()) {
			p, err := parseFilePermissions(fc, strings.TrimSuffix(line, "\n"))
			if err != nil {
				return nil, fmt.Errorf("cannot read the permissions of the %s files: %w", fc.name, err)
			}
			permissions = append(permissions, p)
		}
	}

	return permissions, nil
}

// parseFilePermissions parses a line of probeScript.
func parseFilePermissions(fc fileComponent, line string) (FilePermissions, error) {
	fields := strings.Split(line, "\t")
	if len(fields) < 4 {
		return FilePermissions{}, fmt.Errorf("unexpected output %q", line)
	}

	p := FilePermissions{
		Component:  fc.name,
		Private:    !fc.public,
		Path:       path.Clean(fields[1]),
		ProjectDir: fields[2],
	}
	if fields[3] == probeNew {
		p.New = true
		return p, nil
	}

	if len(fields) != 10 {
		return FilePermissions{}, fmt.Errorf("unexpected output %q", line)
	}
	p.Owner = Owner{IDs: fields[3], Names: fields[4]}
	p.DirectoryOwner = Owner{IDs: fields[5], Names: fields[6]}
	p.DirMode, p.FileMode = fields[7], fields[8]
	p.ACL = fields[9] == "+"

	return p, nil
}
