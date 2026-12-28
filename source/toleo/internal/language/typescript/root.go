package typescript

import (
	"bufio"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

// The package managers a workspace can use.
const (
	managerNPM       = "npm"
	managerPNPM      = "pnpm"
	managerYarn1     = "yarn1"
	managerYarnBerry = "yarn-berry"
)

// The files that name a workspace and its package manager.
const (
	manifestName      = "package.json"
	pnpmWorkspaceName = "pnpm-workspace.yaml"
	npmLockName       = "package-lock.json"
	pnpmLockName      = "pnpm-lock.yaml"
	yarnLockName      = "yarn.lock"
)

// lockNames are the lockfiles of the managers toleo edits, by manager, in the
// order a message names them. yarn.lock is the file of both yarn formats.
var lockNames = []string{npmLockName, pnpmLockName, yarnLockName}

// unsupportedLocks are the lockfiles of managers toleo does not edit.
var unsupportedLocks = []string{"npm-shrinkwrap.json", "bun.lock", "bun.lockb"}

// workspaceRoot returns the directory of the nearest ancestor of dir, dir
// included, whose package.json has a workspaces key or that holds a
// pnpm-workspace.yaml. "." is the repository root.
func workspaceRoot(fsys fs.FS, dir string) (string, error) {
	for d := dir; ; d = path.Dir(d) {
		if _, err := fs.Stat(fsys, path.Join(d, pnpmWorkspaceName)); err == nil {
			return d, nil
		}
		data, err := fs.ReadFile(fsys, path.Join(d, manifestName))
		if err == nil {
			ms, err := parse(data)
			if err != nil {
				return "", fmt.Errorf("%s: %w", path.Join(d, manifestName), err)
			}
			if _, ok := lookup(ms, "workspaces"); ok {
				return d, nil
			}
		}
		if d == "." {
			return "", fmt.Errorf("no workspace root: no package.json with workspaces or %s in %s or above", pnpmWorkspaceName, dir)
		}
	}
}

// managerOf identifies the package manager of the workspace at root by its
// lockfile. A workspace without a lockfile, with several and with one toleo
// does not edit is an error.
func managerOf(fsys fs.FS, root string) (string, error) {
	var found []string
	for _, name := range append(append([]string(nil), lockNames...), unsupportedLocks...) {
		if _, err := fs.Stat(fsys, path.Join(root, name)); err == nil {
			found = append(found, name)
		}
	}
	switch {
	case len(found) == 0:
		return "", fmt.Errorf("no lockfile in %s: expected one of %s", root, strings.Join(lockNames, ", "))
	case len(found) > 1:
		return "", fmt.Errorf("more than one lockfile in %s: %s", root, strings.Join(found, ", "))
	}
	switch found[0] {
	case npmLockName:
		return managerNPM, nil
	case pnpmLockName:
		return managerPNPM, nil
	case yarnLockName:
		return yarnManager(fsys, root)
	}
	return "", fmt.Errorf("unrecognised lockfile %s in %s: expected one of %s", found[0], root, strings.Join(lockNames, ", "))
}

// yarnManager identifies the format of the yarn.lock at root by its header: the
// lines up to the first one that is neither blank nor a comment. The rest of the
// file is not read.
func yarnManager(fsys fs.FS, root string) (string, error) {
	f, err := fsys.Open(path.Join(root, yarnLockName))
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		line := lines.Text()
		switch {
		case strings.HasPrefix(line, "__metadata:"):
			return managerYarnBerry, nil
		case strings.HasPrefix(line, "#") && strings.Contains(line, "# yarn lockfile v1"):
			return managerYarn1, nil
		}
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "#") {
			break
		}
	}
	if err := lines.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("unrecognised %s in %s: neither a yarn v1 nor a yarn berry header", yarnLockName, root)
}

// isYarn reports whether manager is yarn, of either lockfile format.
func isYarn(manager string) bool {
	return manager == managerYarn1 || manager == managerYarnBerry
}

// lockName is the lockfile of a manager.
func lockName(manager string) string {
	switch manager {
	case managerNPM:
		return npmLockName
	case managerPNPM:
		return pnpmLockName
	}
	return yarnLockName
}

// relativeTo returns dir relative to root, "." for the root itself.
func relativeTo(root, dir string) string {
	if root == "." {
		return dir
	}
	if dir == root {
		return "."
	}
	return strings.TrimPrefix(dir, root+"/")
}
