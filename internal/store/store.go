// Package store manages oi-version's on-disk layout: installed versions,
// the active symlink, and the cache directory.
//
//	~/.oi-version/
//	  versions/<os>-<arch>/<version>/openshift-install
//	  bin/openshift-install -> ../versions/<os>-<arch>/<version>/openshift-install
//	  cache/
package store

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/nbugrovs/oi-version/internal/mirror"
	"github.com/nbugrovs/oi-version/internal/semverutil"
)

const binaryName = "openshift-install"

// Store roots all paths at Home (normally ~/.oi-version).
type Store struct {
	Home   string
	Target mirror.Target
}

// New returns a Store rooted at home for the host's OS/arch.
func New(home string) *Store {
	return &Store{
		Home: home,
		Target: mirror.Target{
			OS:   runtime.GOOS,
			Arch: runtime.GOARCH,
		},
	}
}

// DefaultHome returns ~/.oi-version, honoring $OI_VERSION_HOME if set.
func DefaultHome() (string, error) {
	if h := os.Getenv("OI_VERSION_HOME"); h != "" {
		return h, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("determining home directory: %w", err)
	}
	return filepath.Join(home, ".oi-version"), nil
}

// VersionsDir is the directory holding all installed versions for the
// store's target platform.
func (s *Store) VersionsDir() string {
	return filepath.Join(s.Home, "versions", s.Target.String())
}

// VersionDir is the directory holding one installed version's files.
func (s *Store) VersionDir(version string) string {
	return filepath.Join(s.VersionsDir(), version)
}

// BinaryPath is the path to the openshift-install binary for an installed
// version.
func (s *Store) BinaryPath(version string) string {
	return filepath.Join(s.VersionDir(version), binaryName)
}

// BinDir is the directory that should be added to PATH.
func (s *Store) BinDir() string {
	return filepath.Join(s.Home, "bin")
}

// ActiveLink is the symlink that PATH resolution picks up.
func (s *Store) ActiveLink() string {
	return filepath.Join(s.BinDir(), binaryName)
}

// CacheDir holds cached remote-listing data.
func (s *Store) CacheDir() string {
	return filepath.Join(s.Home, "cache")
}

// EnsureLayout creates the directories required for the store to function.
func (s *Store) EnsureLayout() error {
	for _, dir := range []string{s.VersionsDir(), s.BinDir(), s.CacheDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("creating %s: %w", dir, err)
		}
	}
	return nil
}

// IsInstalled reports whether version has a binary present on disk.
func (s *Store) IsInstalled(version string) bool {
	info, err := os.Stat(s.BinaryPath(version))
	return err == nil && !info.IsDir()
}

// Installed returns every installed version for the store's target,
// sorted newest first.
func (s *Store) Installed() ([]string, error) {
	entries, err := os.ReadDir(s.VersionsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", s.VersionsDir(), err)
	}

	var versions []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if s.IsInstalled(e.Name()) {
			versions = append(versions, e.Name())
		}
	}
	semverutil.SortDescending(versions)
	return versions, nil
}

// Current returns the version the active symlink points at, or "" if no
// version is active.
func (s *Store) Current() (string, error) {
	target, err := os.Readlink(s.ActiveLink())
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("reading active symlink: %w", err)
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(s.BinDir(), target)
	}
	// The active version is the parent directory name of the binary.
	return filepath.Base(filepath.Dir(target)), nil
}

// Use atomically points the active symlink at an installed version. It
// fails if the version is not installed.
func (s *Store) Use(version string) error {
	if !s.IsInstalled(version) {
		return fmt.Errorf("%s is not installed (run: oi-version install %s)", version, version)
	}
	if err := s.EnsureLayout(); err != nil {
		return err
	}

	target := s.BinaryPath(version)
	link := s.ActiveLink()
	tmp := link + ".tmp"

	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return fmt.Errorf("creating symlink: %w", err)
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("activating %s: %w", version, err)
	}
	return nil
}

// LinkExternal points an arbitrary PATH location (e.g.
// ~/.local/bin/openshift-install) at the store's active symlink, so a
// shell that already has that directory on PATH picks up whichever
// version is active without needing ~/.oi-version/bin added too.
//
// Linking the external path to ActiveLink (rather than directly to a
// version's binary) means it never needs to be touched again: switching
// versions with Use continues to work through it transparently.
//
// If path already points at ActiveLink, this is a no-op. If it exists as
// something else (a plain file, or a symlink elsewhere), it is left alone
// unless force is true, in which case it is renamed aside (and the backup
// path is returned) before the new symlink is created.
func (s *Store) LinkExternal(path string, force bool) (backup string, err error) {
	link := s.ActiveLink()

	info, err := os.Lstat(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("checking %s: %w", path, err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", fmt.Errorf("creating %s: %w", filepath.Dir(path), err)
		}
		if err := os.Symlink(link, path); err != nil {
			return "", fmt.Errorf("linking %s: %w", path, err)
		}
		return "", nil
	}

	if info.Mode()&os.ModeSymlink != 0 {
		existing, readErr := os.Readlink(path)
		if readErr == nil && existing == link {
			return "", nil
		}
		if !force {
			return "", fmt.Errorf("%s already exists as a symlink to %s; pass --force to relink it to %s", path, existing, link)
		}
		if err := os.Remove(path); err != nil {
			return "", fmt.Errorf("removing existing symlink %s: %w", path, err)
		}
		if err := os.Symlink(link, path); err != nil {
			return "", fmt.Errorf("linking %s: %w", path, err)
		}
		return "", nil
	}

	if !force {
		return "", fmt.Errorf("%s already exists and isn't managed by oi-version; pass --force to replace it (the existing file will be backed up, not deleted)", path)
	}

	backup = path + ".pre-oi-version"
	if _, statErr := os.Lstat(backup); statErr == nil {
		backup = fmt.Sprintf("%s.pre-oi-version.%s", path, time.Now().Format("20060102-150405"))
	}
	if err := os.Rename(path, backup); err != nil {
		return "", fmt.Errorf("backing up %s: %w", path, err)
	}
	if err := os.Symlink(link, path); err != nil {
		_ = os.Rename(backup, path)
		return "", fmt.Errorf("linking %s: %w", path, err)
	}
	return backup, nil
}

// Remove deletes an installed version. If it is the active version, Remove
// refuses unless force is true, in which case the active symlink is also
// cleared.
func (s *Store) Remove(version string, force bool) error {
	if !s.IsInstalled(version) {
		return fmt.Errorf("%s is not installed", version)
	}

	current, err := s.Current()
	if err != nil {
		return err
	}
	if current == version {
		if !force {
			return fmt.Errorf("%s is the active version; pass --force to remove it anyway", version)
		}
		if err := os.Remove(s.ActiveLink()); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("clearing active symlink: %w", err)
		}
	}

	if err := os.RemoveAll(s.VersionDir(version)); err != nil {
		return fmt.Errorf("removing %s: %w", version, err)
	}
	return nil
}
