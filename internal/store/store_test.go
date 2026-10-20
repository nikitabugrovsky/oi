package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nbugrovs/oi-version/internal/mirror"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	home := t.TempDir()
	s := New(home)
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

	if !s.IsInstalled("4.22.19") {
		t.Error("expected 4.22.19 to be installed")
	}
	if s.IsInstalled("4.99.0") {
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
	if s.IsInstalled("4.21.0") {
		t.Error("4.21.0 should have been removed")
	}

	if err := s.Remove("4.22.19", true); err != nil {
		t.Fatalf("Remove active version with --force: %v", err)
	}
	if s.IsInstalled("4.22.19") {
		t.Error("4.22.19 should have been removed")
	}
	current, err := s.Current()
	if err != nil {
		t.Fatalf("Current: %v", err)
	}
	if current != "" {
		t.Fatalf("Current() = %q after forced removal, want empty", current)
	}
}
