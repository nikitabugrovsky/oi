package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nikitabugrovsky/oi/internal/mirror"
	"github.com/nikitabugrovsky/oi/internal/store"
)

// fakeMirror is an in-process stand-in for the OpenShift client mirror,
// serving a directory listing, per-version sha256sum.txt files, and
// per-version tarballs for the host's platform (the CLI always installs
// for the host platform, so the fixture mirrors that).
type fakeMirror struct {
	*httptest.Server

	target       mirror.Target
	artifactName map[string]string // version -> tarball filename
	tarballs     map[string][]byte // version -> tarball contents
	sumLines     map[string]string // version -> sha256sum.txt contents

	// corruptChecksums makes the served checksums not match the tarballs.
	corruptChecksums bool
}

func newFakeMirror(t *testing.T, versions ...string) *fakeMirror {
	t.Helper()

	target := mirror.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
	if _, err := mirror.ArtifactName("0.0.0", target); err != nil {
		t.Skipf("host platform %s unsupported by the mirror layout: %v", target, err)
	}

	fm := &fakeMirror{
		target:       target,
		artifactName: make(map[string]string, len(versions)),
		tarballs:     make(map[string][]byte, len(versions)),
		sumLines:     make(map[string]string, len(versions)),
	}

	var listing strings.Builder
	listing.WriteString("<html><body>\n")
	for _, v := range versions {
		tarball := buildFakeTarball(t, "fake-openshift-install-"+v)
		name, err := mirror.ArtifactName(v, target)
		if err != nil {
			t.Fatalf("artifact name for %s: %v", v, err)
		}
		sum := sha256.Sum256(tarball)
		fm.artifactName[v] = name
		fm.tarballs[v] = tarball
		fm.sumLines[v] = hex.EncodeToString(sum[:]) + "  " + name + "\n"
		fmt.Fprintf(&listing, "<a href=\"%s/\">%s/</a>\n", v, v)
	}
	listing.WriteString("</body></html>\n")

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(listing.String()))
	})
	for _, v := range versions {
		v := v
		mux.HandleFunc("/"+v+"/sha256sum.txt", func(w http.ResponseWriter, r *http.Request) {
			line := fm.sumLines[v]
			if fm.corruptChecksums {
				line = strings.Repeat("0", 64) + "  " + fm.artifactName[v] + "\n"
			}
			_, _ = w.Write([]byte(line))
		})
		mux.HandleFunc("/"+v+"/"+fm.artifactName[v], func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(fm.tarballs[v])
		})
	}

	fm.Server = httptest.NewServer(mux)
	t.Cleanup(fm.Close)
	return fm
}

func buildFakeTarball(t *testing.T, binaryContents string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		"openshift-install": binaryContents,
		"README.md":         "fake release\n",
	}
	for name, contents := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(contents))}); err != nil {
			t.Fatalf("tar header: %v", err)
		}
		if _, err := tw.Write([]byte(contents)); err != nil {
			t.Fatalf("tar write: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

// run executes oi with the given flags/arguments against a temporary
// --home and the fake mirror, returning captured stdout and the command
// error, if any.
func run(t *testing.T, home, mirrorURL string, args ...string) (string, error) {
	t.Helper()

	a := &app{}
	root := a.newRootCmd()
	root.SetArgs(append([]string{"--home", home, "--mirror-url", mirrorURL}, args...))

	var err error
	out := captureStdout(t, func() { err = root.Execute() })
	return out, err
}

// captureStdout runs fn with os.Stdout redirected into a pipe and returns
// everything fn printed.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	saved := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = saved }()

	fn()

	if err := w.Close(); err != nil {
		t.Fatalf("closing pipe: %v", err)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading captured stdout: %v", err)
	}
	return string(data)
}

func lines(out string) []string {
	var result []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		l = strings.TrimLeft(l, "\r")
		if l != "" {
			result = append(result, l)
		}
	}
	return result
}

func TestListEmpty(t *testing.T) {
	fm := newFakeMirror(t, "4.22.19")
	home := t.TempDir()

	out, err := run(t, home, fm.URL, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(out, "no versions installed") {
		t.Fatalf("unexpected list output: %q", out)
	}
}

func TestInstallUseCurrentWhichList(t *testing.T) {
	fm := newFakeMirror(t, "4.22.19", "4.21.3")
	home := t.TempDir()

	out, err := run(t, home, fm.URL, "install", "4.22.19", "--use")
	if err != nil {
		t.Fatalf("install --use: %v\noutput: %q", err, out)
	}

	// current reports the active version and the managed symlink.
	out, err = run(t, home, fm.URL, "current")
	if err != nil {
		t.Fatalf("current: %v", err)
	}
	if !strings.HasPrefix(out, "4.22.19 (") {
		t.Fatalf("unexpected current output: %q", out)
	}

	// which prints the binary path, and the binary is really there.
	out, err = run(t, home, fm.URL, "which")
	if err != nil {
		t.Fatalf("which: %v", err)
	}
	binaryPath := strings.TrimSpace(out)
	if filepath.Base(binaryPath) != "openshift-install" {
		t.Fatalf("unexpected which output: %q", out)
	}
	if _, err := os.Stat(binaryPath); err != nil {
		t.Fatalf("which printed a path that doesn't exist (%s): %v", binaryPath, err)
	}

	// The installed binary must be executable and contain the fake payload.
	got, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatalf("reading installed binary: %v", err)
	}
	if string(got) != "fake-openshift-install-4.22.19" {
		t.Fatalf("unexpected binary contents: %q", got)
	}

	// list shows the active marker.
	out, err = run(t, home, fm.URL, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if got := lines(out); len(got) != 1 || got[0] != "* 4.22.19" {
		t.Fatalf("unexpected list output: %q", out)
	}
}

func TestInstallMultipleAndUse(t *testing.T) {
	fm := newFakeMirror(t, "4.22.19", "4.21.3")
	home := t.TempDir()

	if _, err := run(t, home, fm.URL, "install", "4.22.19", "--use"); err != nil {
		t.Fatalf("install 4.22.19: %v", err)
	}
	if _, err := run(t, home, fm.URL, "install", "4.21.3"); err != nil {
		t.Fatalf("install 4.21.3: %v", err)
	}

	// list shows both, newest first, with the active marker on 4.22.19.
	out, err := run(t, home, fm.URL, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if got := lines(out); len(got) != 2 || got[0] != "* 4.22.19" || got[1] != "  4.21.3" {
		t.Fatalf("unexpected list output: %q", out)
	}

	// use switches the active version.
	if _, err := run(t, home, fm.URL, "use", "4.21.3"); err != nil {
		t.Fatalf("use: %v", err)
	}
	out, err = run(t, home, fm.URL, "current")
	if err != nil {
		t.Fatalf("current: %v", err)
	}
	if !strings.HasPrefix(out, "4.21.3 (") {
		t.Fatalf("unexpected current output after use: %q", out)
	}
}

func TestInstallAlreadyInstalledDoesNotHitNetwork(t *testing.T) {
	fm := newFakeMirror(t, "4.22.19")
	home := t.TempDir()

	if _, err := run(t, home, fm.URL, "install", "4.22.19", "--use"); err != nil {
		t.Fatalf("install: %v", err)
	}

	// Shut the mirror down: the second install must be a pure no-op.
	fm.Close()

	out, err := run(t, home, fm.URL, "install", "4.22.19")
	if err != nil {
		t.Fatalf("second install should not error: %v", err)
	}
	if !strings.Contains(out, "already installed") {
		t.Fatalf("unexpected second-install output: %q", out)
	}
}

func TestInstallChecksumMismatch(t *testing.T) {
	fm := newFakeMirror(t, "4.22.19")
	fm.corruptChecksums = true
	home := t.TempDir()

	_, err := run(t, home, fm.URL, "install", "4.22.19")
	if err == nil {
		t.Fatal("expected checksum mismatch error")
	}
	if !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("unexpected error: %v", err)
	}

	s := store.New(home)
	installed, err := s.IsInstalled("4.22.19")
	if err != nil {
		t.Fatalf("IsInstalled: %v", err)
	}
	if installed {
		t.Fatal("version should not be installed after a checksum mismatch")
	}
}

func TestInstallSkipVerify(t *testing.T) {
	fm := newFakeMirror(t, "4.22.19")
	fm.corruptChecksums = true
	home := t.TempDir()

	if _, err := run(t, home, fm.URL, "install", "4.22.19", "--skip-verify"); err != nil {
		t.Fatalf("install --skip-verify: %v", err)
	}
	installed, err := store.New(home).IsInstalled("4.22.19")
	if err != nil {
		t.Fatalf("IsInstalled: %v", err)
	}
	if !installed {
		t.Fatal("expected version to be installed when verification is skipped")
	}
}

func TestListRemote(t *testing.T) {
	fm := newFakeMirror(t, "4.22.19", "4.21.3", "4.20.0")
	home := t.TempDir()

	// Install two of the three; the newest one is active.
	if _, err := run(t, home, fm.URL, "install", "4.22.19", "--use"); err != nil {
		t.Fatalf("install: %v", err)
	}
	if _, err := run(t, home, fm.URL, "install", "4.21.3"); err != nil {
		t.Fatalf("install: %v", err)
	}

	out, err := run(t, home, fm.URL, "list-remote")
	if err != nil {
		t.Fatalf("list-remote: %v", err)
	}
	if got := lines(out); len(got) != 3 ||
		got[0] != "* 4.22.19" || got[1] != "+ 4.21.3" || got[2] != "  4.20.0" {
		t.Fatalf("unexpected list-remote output: %q", out)
	}

	out, err = run(t, home, fm.URL, "list-remote", "--limit", "2")
	if err != nil {
		t.Fatalf("list-remote --limit: %v", err)
	}
	if got := lines(out); len(got) != 2 {
		t.Fatalf("expected 2 lines with --limit 2, got %q", out)
	}
}

func TestUseNotInstalled(t *testing.T) {
	fm := newFakeMirror(t, "4.22.19")
	home := t.TempDir()

	_, err := run(t, home, fm.URL, "use", "9.9.9")
	if err == nil {
		t.Fatal("expected error using a version that isn't installed")
	}
	if !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestWhichNoActiveVersion(t *testing.T) {
	fm := newFakeMirror(t, "4.22.19")
	home := t.TempDir()

	_, err := run(t, home, fm.URL, "which")
	if err == nil {
		t.Fatal("expected error with no active version")
	}
	if !strings.Contains(err.Error(), "no version is active") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestUninstall(t *testing.T) {
	fm := newFakeMirror(t, "4.22.19", "4.21.3")
	home := t.TempDir()

	for _, v := range []string{"4.22.19", "4.21.3"} {
		if _, err := run(t, home, fm.URL, "install", v, "--use"); err != nil {
			t.Fatalf("install %s: %v", v, err)
		}
	}

	// The active version refuses to be removed without --force.
	_, err := run(t, home, fm.URL, "uninstall", "4.21.3")
	if err == nil {
		t.Fatal("expected error uninstalling the active version")
	}
	if !strings.Contains(err.Error(), "active version") {
		t.Fatalf("unexpected error: %v", err)
	}

	// A non-active version is removed cleanly.
	if _, err := run(t, home, fm.URL, "uninstall", "4.22.19"); err != nil {
		t.Fatalf("uninstall non-active: %v", err)
	}

	// With --force the active version goes too, and nothing is active.
	if _, err := run(t, home, fm.URL, "uninstall", "4.21.3", "--force"); err != nil {
		t.Fatalf("uninstall --force: %v", err)
	}
	s := store.New(home)
	installed, err := s.IsInstalled("4.21.3")
	if err != nil {
		t.Fatalf("IsInstalled: %v", err)
	}
	if installed {
		t.Fatal("version should be gone after uninstall --force")
	}
	if current, err := s.Current(); err != nil || current != "" {
		t.Fatalf("nothing should be active after removing the active version (current=%q err=%v)", current, err)
	}
}

func TestLink(t *testing.T) {
	fm := newFakeMirror(t, "4.22.19")
	home := t.TempDir()
	external := filepath.Join(t.TempDir(), "somewhere", "openshift-install")

	if _, err := run(t, home, fm.URL, "install", "4.22.19", "--use"); err != nil {
		t.Fatalf("install: %v", err)
	}

	// link creates parent directories and the symlink.
	if _, err := run(t, home, fm.URL, "link", external); err != nil {
		t.Fatalf("link: %v", err)
	}
	s := store.New(home)
	linkTarget, err := os.Readlink(external)
	if err != nil {
		t.Fatalf("external link should be a symlink: %v", err)
	}
	if linkTarget != s.ActiveLink() {
		t.Fatalf("external link points at %q, want %q", linkTarget, s.ActiveLink())
	}

	// Re-linking the same path is a no-op.
	if _, err := run(t, home, fm.URL, "link", external); err != nil {
		t.Fatalf("re-link: %v", err)
	}

	// A real file at the target refuses to be replaced without --force.
	plain := filepath.Join(t.TempDir(), "plain", "openshift-install")
	if err := os.MkdirAll(filepath.Dir(plain), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(plain, []byte("manual download"), 0o755); err != nil {
		t.Fatalf("writing plain file: %v", err)
	}
	if _, err := run(t, home, fm.URL, "link", plain); err == nil {
		t.Fatal("expected link over an existing file to fail without --force")
	}

	out, err := run(t, home, fm.URL, "link", plain, "--force")
	if err != nil {
		t.Fatalf("link --force: %v", err)
	}
	if !strings.Contains(out, "backed up previous file to") {
		t.Fatalf("expected backup notice in output: %q", out)
	}
	backup, err := os.ReadFile(plain + ".pre-oi")
	if err != nil {
		t.Fatalf("backup file should exist: %v", err)
	}
	if string(backup) != "manual download" {
		t.Fatalf("unexpected backup contents: %q", backup)
	}
}

func TestUnknownSource(t *testing.T) {
	home := t.TempDir()

	// No --mirror-url: with the mirror override in place, --source is
	// never consulted, so the bad value has to be reached on its own.
	_, err := run(t, home, "", "--source", "bogus", "list")
	if err == nil {
		t.Fatal("expected error for unknown --source")
	}
	if !strings.Contains(err.Error(), `unknown --source "bogus"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestProgressPrinterRateLimitsAndFinalizes(t *testing.T) {
	print := newProgressPrinter()

	// Two rapid intermediate updates: only the first prints.
	intermediate := captureStdout(t, func() {
		print(100, 1000, false)
		print(200, 1000, false)
	})
	if got := strings.Count(intermediate, "\r"); got != 1 {
		t.Fatalf("expected exactly one throttled intermediate update, got %d in %q", got, intermediate)
	}

	// The final update always prints — even immediately after an
	// intermediate one — and carries the true byte count, including
	// when the mirror under-reported the total.
	final := captureStdout(t, func() {
		print(1536, 1000, true)
	})
	if !strings.Contains(final, "1.5 KiB") {
		t.Fatalf("expected final count of 1.5 KiB, got %q", final)
	}
}

func TestExpandHome(t *testing.T) {
	cases := []struct {
		home, path, want string
	}{
		{"/home/u", "~", "/home/u"},
		{"/home/u", "~/bin/oi", "/home/u/bin/oi"},
		{"/home/u", "relative/path", "relative/path"},
		{"/home/u", "~otheruser/bin", "~otheruser/bin"},
		{"/home/u", "/abs/path", "/abs/path"},
	}
	for _, c := range cases {
		if got := expandHome(c.home, c.path); got != c.want {
			t.Errorf("expandHome(%q, %q) = %q, want %q", c.home, c.path, got, c.want)
		}
	}
}

func TestHumanBytes(t *testing.T) {
	cases := []struct {
		n    int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1024, "1.0 KiB"},
		{1536, "1.5 KiB"},
		{5 * 1024 * 1024, "5.0 MiB"},
		{3 * 1024 * 1024 * 1024, "3.0 GiB"},
	}
	for _, c := range cases {
		if got := humanBytes(c.n); got != c.want {
			t.Errorf("humanBytes(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}
