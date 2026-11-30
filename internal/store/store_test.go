package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nikitabugrovsky/oi/internal/mirror"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	home := t.TempDir()
	// Canonicalize the home directory: on macOS, t.TempDir() lives under
	// /var/folders/... but filepath.EvalSymlinks resolves that to
	// /private/var/folders/..., which would otherwise make every
	// resolved-path comparison in these tests fail on darwin.
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", home, err)
	}
	s := New(realHome)
	s.Target = mirror.Target{OS: "linux", Arch: "amd64"}
	if err := s.EnsureLayout(); err != nil {
		t.Fatalf("EnsureLayout: %v", err)
	}
	return s
}

// installFake writes a fake binary for version directly, bypassing the
// installer, so store behavior can be tested in isolation.
func installFake(t *testing.T, s *Store, version string) {
	t.Helper()
	dir := s.VersionDir(version)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(s.BinaryPath(version), []byte("fake-"+version), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func TestInstalledAndIsInstalled(t *testing.T) {
	s := newTestStore(t)

	if got, err := s.Installed(); err != nil || len(got) != 0 {
		t.Fatalf("Installed() = %v, %v, want empty, nil", got, err)
	}

	installFake(t, s, "4.22.19")
	installFake(t, s, "4.9.0")
	installFake(t, s, "4.10.0")

	installed, err := s.IsInstalled("4.22.19")
	if err != nil {
		t.Fatalf("IsInstalled: %v", err)
	}
	if !installed {
		t.Error("expected 4.22.19 to be installed")
	}
	installed, err = s.IsInstalled("4.99.0")
	if err != nil {
		t.Fatalf("IsInstalled: %v", err)
	}
	if installed {
		t.Error("expected 4.99.0 to not be installed")
	}
	got, err := s.Installed()
	if err != nil {
		t.Fatalf("Installed: %v", err)
	}
	want := []string{"4.22.19", "4.10.0", "4.9.0"}
	if len(got) != len(want) {
		t.Fatalf("Installed() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Installed() = %v, want %v", got, want)
		}
	}
}

func TestUseAndCurrent(t *testing.T) {
	s := newTestStore(t)
	installFake(t, s, "4.22.19")

	if err := s.Use("4.99.0"); err == nil {
		t.Fatal("expected error switching to an uninstalled version")
	}

	if err := s.Use("4.22.19"); err != nil {
		t.Fatalf("Use: %v", err)
	}

	current, err := s.Current()
	if err != nil {
		t.Fatalf("Current: %v", err)
	}
	if current != "4.22.19" {
		t.Fatalf("Current() = %q, want 4.22.19", current)
	}

	// Switching again should atomically replace the symlink without error.
	installFake(t, s, "4.21.0")
	if err := s.Use("4.21.0"); err != nil {
		t.Fatalf("Use (switch): %v", err)
	}
	current, err = s.Current()
	if err != nil {
		t.Fatalf("Current: %v", err)
	}
	if current != "4.21.0" {
		t.Fatalf("Current() = %q, want 4.21.0", current)
	}

	// Active link resolves to an executable file.
	resolved, err := filepath.EvalSymlinks(s.ActiveLink())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if resolved != s.BinaryPath("4.21.0") {
		t.Fatalf("active link resolves to %q, want %q", resolved, s.BinaryPath("4.21.0"))
	}
}

func TestCurrentWithNoActiveVersion(t *testing.T) {
	s := newTestStore(t)
	current, err := s.Current()
	if err != nil {
		t.Fatalf("Current: %v", err)
	}
	if current != "" {
		t.Fatalf("Current() = %q, want empty", current)
	}
}

func TestLinkExternalCreatesWhenMissing(t *testing.T) {
	s := newTestStore(t)
	installFake(t, s, "4.22.19")
	if err := s.Use("4.22.19"); err != nil {
		t.Fatalf("Use: %v", err)
	}

	extDir := t.TempDir()
	extPath := filepath.Join(extDir, "nested", "openshift-install")

	backup, err := s.LinkExternal(extPath, false)
	if err != nil {
		t.Fatalf("LinkExternal: %v", err)
	}
	if backup != "" {
		t.Fatalf("expected no backup, got %q", backup)
	}

	target, err := os.Readlink(extPath)
	if err != nil {
		t.Fatalf("Readlink: %v", err)
	}
	if target != s.ActiveLink() {
		t.Fatalf("link target = %q, want %q", target, s.ActiveLink())
	}

	resolved, err := filepath.EvalSymlinks(extPath)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if resolved != s.BinaryPath("4.22.19") {
		t.Fatalf("resolved = %q, want %q", resolved, s.BinaryPath("4.22.19"))
	}
}

func TestLinkExternalNoopWhenAlreadyCorrect(t *testing.T) {
	s := newTestStore(t)
	installFake(t, s, "4.22.19")
	if err := s.Use("4.22.19"); err != nil {
		t.Fatalf("Use: %v", err)
	}
	extPath := filepath.Join(t.TempDir(), "openshift-install")

	if _, err := s.LinkExternal(extPath, false); err != nil {
		t.Fatalf("first LinkExternal: %v", err)
	}
	// Calling again without --force must not error, since it's already correct.
	backup, err := s.LinkExternal(extPath, false)
	if err != nil {
		t.Fatalf("second LinkExternal: %v", err)
	}
	if backup != "" {
		t.Fatalf("expected no backup on noop, got %q", backup)
	}
}

func TestLinkExternalRefusesExistingFileWithoutForce(t *testing.T) {
	s := newTestStore(t)
	installFake(t, s, "4.22.19")
	if err := s.Use("4.22.19"); err != nil {
		t.Fatalf("Use: %v", err)
	}

	extPath := filepath.Join(t.TempDir(), "openshift-install")
	if err := os.WriteFile(extPath, []byte("pre-existing binary"), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if _, err := s.LinkExternal(extPath, false); err == nil {
		t.Fatal("expected an error without --force")
	}

	// The original file must be untouched.
	got, err := os.ReadFile(extPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "pre-existing binary" {
		t.Fatalf("pre-existing file was modified: %q", got)
	}
}

func TestLinkExternalBacksUpExistingFileWithForce(t *testing.T) {
	s := newTestStore(t)
	installFake(t, s, "4.22.19")
	if err := s.Use("4.22.19"); err != nil {
		t.Fatalf("Use: %v", err)
	}

	extPath := filepath.Join(t.TempDir(), "openshift-install")
	if err := os.WriteFile(extPath, []byte("pre-existing binary"), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	backup, err := s.LinkExternal(extPath, true)
	if err != nil {
		t.Fatalf("LinkExternal with force: %v", err)
	}
	if backup == "" {
		t.Fatal("expected a backup path")
	}

	backedUp, err := os.ReadFile(backup)
	if err != nil {
		t.Fatalf("reading backup: %v", err)
	}
	if string(backedUp) != "pre-existing binary" {
		t.Fatalf("backup contents = %q, want %q", backedUp, "pre-existing binary")
	}

	resolved, err := filepath.EvalSymlinks(extPath)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if resolved != s.BinaryPath("4.22.19") {
		t.Fatalf("resolved = %q, want %q", resolved, s.BinaryPath("4.22.19"))
	}
}

func TestLinkExternalRefusesForeignSymlinkWithoutForce(t *testing.T) {
	s := newTestStore(t)
	installFake(t, s, "4.22.19")
	if err := s.Use("4.22.19"); err != nil {
		t.Fatalf("Use: %v", err)
	}

	elsewhere := filepath.Join(t.TempDir(), "elsewhere-binary")
	if err := os.WriteFile(elsewhere, []byte("x"), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	extPath := filepath.Join(t.TempDir(), "openshift-install")
	if err := os.Symlink(elsewhere, extPath); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	if _, err := s.LinkExternal(extPath, false); err == nil {
		t.Fatal("expected an error without --force")
	}

	if _, err := s.LinkExternal(extPath, true); err != nil {
		t.Fatalf("LinkExternal with force: %v", err)
	}
	target, err := os.Readlink(extPath)
	if err != nil {
		t.Fatalf("Readlink: %v", err)
	}
	if target != s.ActiveLink() {
		t.Fatalf("link target = %q, want %q", target, s.ActiveLink())
	}
}

func TestUseAndRemoveRejectPathLikeVersions(t *testing.T) {
	s := newTestStore(t)
	installFake(t, s, "4.22.19")
	if err := s.Use("4.22.19"); err != nil {
		t.Fatalf("Use: %v", err)
	}

	for _, v := range []string{
		"./4.22.19", "../4.22.19", "4.22.19/../../elsewhere", ".hidden", ".", "..", "",
	} {
		if err := s.Use(v); err == nil {
			t.Errorf("Use(%q) should reject path-like or hidden version names", v)
		}
		if err := s.Remove(v, true); err == nil {
			t.Errorf("Remove(%q) should reject path-like or hidden version names", v)
		}
	}

	// The active version must be untouched by the rejected attempts.
	current, err := s.Current()
	if err != nil {
		t.Fatalf("Current: %v", err)
	}
	if current != "4.22.19" {
		t.Fatalf("Current() = %q, want 4.22.19", current)
	}
}

func TestIsInstalledReportsInspectionError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root; permission-based inspection errors are unreliable")
	}
	s := newTestStore(t)
	installFake(t, s, "4.22.19")

	if err := os.Chmod(s.VersionDir("4.22.19"), 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(s.VersionDir("4.22.19"), 0o755) })

	if _, err := s.IsInstalled("4.22.19"); err == nil {
		t.Fatal("expected an inspection error for an unreadable version directory")
	}
	if _, err := s.Installed(); err == nil {
		t.Fatal("expected Installed() to propagate the inspection error")
	}
}

func TestLinkExternalSamePathAsActiveLinkIsNoop(t *testing.T) {
	s := newTestStore(t)
	installFake(t, s, "4.22.19")
	if err := s.Use("4.22.19"); err != nil {
		t.Fatalf("Use: %v", err)
	}

	// Even with --force, linking the active link to itself must not
	// replace it.
	backup, err := s.LinkExternal(s.ActiveLink(), true)
	if err != nil {
		t.Fatalf("LinkExternal(ActiveLink): %v", err)
	}
	if backup != "" {
		t.Fatalf("expected no backup, got %q", backup)
	}

	current, err := s.Current()
	if err != nil {
		t.Fatalf("Current: %v", err)
	}
	if current != "4.22.19" {
		t.Fatalf("Current() = %q, want 4.22.19", current)
	}
}

func TestLinkExternalBacksUpForeignSymlink(t *testing.T) {
	s := newTestStore(t)
	installFake(t, s, "4.22.19")
	if err := s.Use("4.22.19"); err != nil {
		t.Fatalf("Use: %v", err)
	}

	elsewhere := filepath.Join(t.TempDir(), "elsewhere-binary")
	if err := os.WriteFile(elsewhere, []byte("x"), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	extPath := filepath.Join(t.TempDir(), "openshift-install")
	if err := os.Symlink(elsewhere, extPath); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	backup, err := s.LinkExternal(extPath, true)
	if err != nil {
		t.Fatalf("LinkExternal with force: %v", err)
	}
	if backup == "" {
		t.Fatal("expected a backup path for the replaced foreign symlink")
	}
	if target, err := os.Readlink(backup); err != nil || target != elsewhere {
		t.Fatalf("backup should preserve the foreign symlink (target=%q err=%v)", target, err)
	}
}

func TestForcedReplacementNeverClobbersEarlierBackup(t *testing.T) {
	s := newTestStore(t)
	installFake(t, s, "4.22.19")
	if err := s.Use("4.22.19"); err != nil {
		t.Fatalf("Use: %v", err)
	}

	extPath := filepath.Join(t.TempDir(), "openshift-install")
	contents := []string{"first download", "second download"}
	backups := make([]string, 0, 2)
	for i, data := range contents {
		if i > 0 {
			// Restore a plain file at extPath for the second round.
			if err := os.Remove(extPath); err != nil {
				t.Fatalf("removing link: %v", err)
			}
		}
		if err := os.WriteFile(extPath, []byte(data), 0o755); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		backup, err := s.LinkExternal(extPath, true)
		if err != nil {
			t.Fatalf("LinkExternal round %d: %v", i, err)
		}
		backups = append(backups, backup)
	}

	if backups[0] == backups[1] {
		t.Fatalf("second forced replacement reused backup %q", backups[0])
	}
	for i, backup := range backups {
		got, err := os.ReadFile(backup)
		if err != nil {
			t.Fatalf("reading backup %s: %v", backup, err)
		}
		if string(got) != contents[i] {
			t.Fatalf("backup %s contents = %q, want %q", backup, got, contents[i])
		}
	}
}

func TestRemove(t *testing.T) {
	s := newTestStore(t)
	installFake(t, s, "4.22.19")
	installFake(t, s, "4.21.0")
	if err := s.Use("4.22.19"); err != nil {
		t.Fatalf("Use: %v", err)
	}

	if err := s.Remove("4.22.19", false); err == nil {
		t.Fatal("expected error removing the active version without --force")
	}

	if err := s.Remove("4.21.0", false); err != nil {
		t.Fatalf("Remove non-active version: %v", err)
	}
	if installed, err := s.IsInstalled("4.21.0"); err != nil || installed {
		t.Errorf("4.21.0 should have been removed (installed=%v err=%v)", installed, err)
	}

	if err := s.Remove("4.22.19", true); err != nil {
		t.Fatalf("Remove active version with --force: %v", err)
	}
	if installed, err := s.IsInstalled("4.22.19"); err != nil || installed {
		t.Errorf("4.22.19 should have been removed (installed=%v err=%v)", installed, err)
	}
	current, err := s.Current()
	if err != nil {
		t.Fatalf("Current: %v", err)
	}
	if current != "" {
		t.Fatalf("Current() = %q after forced removal, want empty", current)
	}
}
