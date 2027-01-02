package config

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
)

// Package-level indirections so tests can redirect every filesystem root the
// loader touches (real ~/.tallyfy, the working dir, /etc/tallyfy) into
// t.TempDir(). Production code never overrides these.
var (
	userHomeDir = os.UserHomeDir
	workingDir  = os.Getwd
	managedDirs = defaultManagedDirs
)

// systemDir holds the managed settings on Linux and macOS. It is a variable
// because the tests in test/e2e build a binary with another folder.
var systemDir = "/etc/tallyfy"

// defaultManagedDirs returns the OS system paths searched for managed
// settings: systemDir (Linux/macOS) or %ProgramData%\Tallyfy (Windows).
func defaultManagedDirs() []string {
	if runtime.GOOS == "windows" {
		pd := os.Getenv("ProgramData")
		if pd == "" {
			return nil
		}
		return []string{filepath.Join(pd, "Tallyfy")}
	}
	return []string{systemDir}
}

// userSettingsPath returns ~/.tallyfy/settings.json, or "" when the home
// directory cannot be determined.
func userSettingsPath() string {
	home, err := userHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".tallyfy", "settings.json")
}

// sameDir reports whether two paths lead to the same directory now, however
// each one is spelled: through a symbolic link, or in another case on a file
// system that ignores case. A path that does not exist is compared by its text.
func sameDir(a, b string) bool {
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return os.SameFile(fa, fb)
}

// InHomeDir reports whether the working folder is the user's home folder. Its
// .tallyfy folder holds the user's own files.
func InHomeDir() bool {
	home, homeErr := userHomeDir()
	cwd, cwdErr := workingDir()
	return homeErr == nil && cwdErr == nil && sameDir(cwd, home)
}

// discoverProjectDir walks up from cwd looking for the nearest directory that
// contains a .tallyfy directory and returns it as the project dir. The walk
// stops (exclusive) at $HOME, because ~/.tallyfy is the user scope and never a
// project, and at the filesystem root.
func discoverProjectDir(cwd, home string) string {
	dir := filepath.Clean(cwd)
	for {
		if home != "" && sameDir(dir, home) {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir { // filesystem root reached; the root itself is not a project
			return ""
		}
		if fi, err := os.Stat(filepath.Join(dir, ".tallyfy")); err == nil && fi.IsDir() {
			return dir
		}
		dir = parent
	}
}

// managedSettingsFiles returns managed-settings.json plus the
// managed-settings.d/*.json drop-ins (sorted alphabetically) for every managed
// dir, in ascending apply order. A file that is not there is no problem for the
// loader. A drop-in folder that cannot be listed is returned itself, so that the
// loader finds out why.
func managedSettingsFiles() []string {
	var files []string
	for _, dir := range managedDirs() {
		files = append(files, filepath.Join(dir, "managed-settings.json"))
		dropDir := filepath.Join(dir, "managed-settings.d")
		entries, err := os.ReadDir(dropDir)
		if err != nil {
			files = append(files, dropDir)
			continue
		}
		var drops []string
		for _, e := range entries {
			if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
				continue
			}
			drops = append(drops, filepath.Join(dropDir, e.Name()))
		}
		sort.Strings(drops)
		files = append(files, drops...)
	}
	return files
}
