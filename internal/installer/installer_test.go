package installer

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/nikitabugrovsky/oi/internal/mirror"
	"github.com/nikitabugrovsky/oi/internal/store"
)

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

type testServer struct {
	version      string
	tarball      []byte
	artifactName string
	badChecksum  bool
}

func newTestServer(t *testing.T, ts *testServer) *httptest.Server {
	t.Helper()
	sum := sha256.Sum256(ts.tarball)
	digest := hex.EncodeToString(sum[:])
	if ts.badChecksum {
		digest = strings.Repeat("0", 64)
	}
	checksumLine := digest + "  " + ts.artifactName + "\n"

	mux := http.NewServeMux()
	mux.HandleFunc("/ocp/"+ts.version+"/sha256sum.txt", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(checksumLine))
	})
	mux.HandleFunc("/ocp/"+ts.version+"/"+ts.artifactName, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(ts.tarball)
	})
	return httptest.NewServer(mux)
}

func newTestInstaller(t *testing.T, srv *httptest.Server) (*Installer, *store.Store) {
	t.Helper()
	s := store.New(t.TempDir())
	s.Target = mirror.Target{OS: "linux", Arch: "amd64"}
	m := mirror.New(srv.URL + "/ocp/")
	return New(m, s), s
}

func TestInstallSuccess(t *testing.T) {
	version := "4.22.19"
	binaryContents := "#!/bin/sh\necho fake-openshift-install\n"
	tarball := buildFakeTarball(t, binaryContents)

	srv := newTestServer(t, &testServer{
		version:      version,
		tarball:      tarball,
		artifactName: "openshift-install-linux-" + version + ".tar.gz",
	})
	defer srv.Close()

	in, s := newTestInstaller(t, srv)

	if err := in.Install(context.Background(), version, Options{}); err != nil {
		t.Fatalf("Install: %v", err)
	}

	installed, err := s.IsInstalled(version)
	if err != nil {
		t.Fatalf("IsInstalled: %v", err)
	}
	if !installed {
		t.Fatal("expected version to be installed")
	}

	got, err := os.ReadFile(s.BinaryPath(version))
	if err != nil {
		t.Fatalf("reading installed binary: %v", err)
	}
	if string(got) != binaryContents {
		t.Fatalf("installed binary contents = %q, want %q", got, binaryContents)
	}

	info, err := os.Stat(s.BinaryPath(version))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Fatal("installed binary should be executable")
	}

	// No staging directories should be left behind.
	entries, err := os.ReadDir(s.VersionsDir())
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".staging-") {
			t.Fatalf("leftover staging directory: %s", e.Name())
		}
	}
}

func TestInstallWithUse(t *testing.T) {
	version := "4.22.19"
	tarball := buildFakeTarball(t, "binary-contents")
	srv := newTestServer(t, &testServer{
		version:      version,
		tarball:      tarball,
		artifactName: "openshift-install-linux-" + version + ".tar.gz",
	})
	defer srv.Close()

	in, s := newTestInstaller(t, srv)
	if err := in.Install(context.Background(), version, Options{Use: true}); err != nil {
		t.Fatalf("Install: %v", err)
	}

	current, err := s.Current()
	if err != nil {
		t.Fatalf("Current: %v", err)
	}
	if current != version {
		t.Fatalf("Current() = %q, want %q", current, version)
	}
}

func TestInstallChecksumMismatch(t *testing.T) {
	version := "4.22.19"
	tarball := buildFakeTarball(t, "binary-contents")
	srv := newTestServer(t, &testServer{
		version:      version,
		tarball:      tarball,
		artifactName: "openshift-install-linux-" + version + ".tar.gz",
		badChecksum:  true,
	})
	defer srv.Close()

	in, s := newTestInstaller(t, srv)
	err := in.Install(context.Background(), version, Options{})
	if err == nil {
		t.Fatal("expected checksum mismatch error")
	}
	if !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("unexpected error: %v", err)
	}
	installed, err := s.IsInstalled(version)
	if err != nil {
		t.Fatalf("IsInstalled: %v", err)
	}
	if installed {
		t.Fatal("version should not be installed after a checksum mismatch")
	}

	entries, err := os.ReadDir(s.VersionsDir())
	if err != nil {
		t.Fatalf("reading versions directory: %v", err)
	}
	for _, e := range entries {
		if e.Name() == version {
			t.Fatal("version directory should not exist after a failed install")
		}
	}
}

func TestInstallSkipVerify(t *testing.T) {
	version := "4.22.19"
	tarball := buildFakeTarball(t, "binary-contents")
	srv := newTestServer(t, &testServer{
		version:      version,
		tarball:      tarball,
		artifactName: "openshift-install-linux-" + version + ".tar.gz",
		badChecksum:  true,
	})
	defer srv.Close()

	in, s := newTestInstaller(t, srv)
	if err := in.Install(context.Background(), version, Options{SkipVerify: true}); err != nil {
		t.Fatalf("Install with SkipVerify: %v", err)
	}
	installed, err := s.IsInstalled(version)
	if err != nil {
		t.Fatalf("IsInstalled: %v", err)
	}
	if !installed {
		t.Fatal("expected version to be installed when verification is skipped")
	}
}

func TestInstallTruncatedArchiveFailsWithoutChecksums(t *testing.T) {
	version := "4.22.19"
	tarball := buildFakeTarball(t, "binary-contents")
	// Cut off exactly the gzip trailer (8 bytes): the tar stream,
	// including the end-of-archive markers, stays intact, so extraction
	// finds the binary but the un-validated gzip trailer must be caught
	// before the version is published.
	srv := newTestServer(t, &testServer{
		version:      version,
		tarball:      tarball[:len(tarball)-8],
		artifactName: "openshift-install-linux-" + version + ".tar.gz",
	})
	defer srv.Close()

	in, s := newTestInstaller(t, srv)
	err := in.Install(context.Background(), version, Options{SkipVerify: true})
	if err == nil {
		t.Fatal("expected an error installing from a truncated archive")
	}
	installed, isErr := s.IsInstalled(version)
	if isErr != nil {
		t.Fatalf("IsInstalled: %v", isErr)
	}
	if installed {
		t.Fatal("version should not be installed from a truncated archive")
	}
}

func TestInstallActivationFailureKeepsInstallation(t *testing.T) {
	version := "4.22.19"
	tarball := buildFakeTarball(t, "binary-contents")
	srv := newTestServer(t, &testServer{
		version:      version,
		tarball:      tarball,
		artifactName: "openshift-install-linux-" + version + ".tar.gz",
	})
	defer srv.Close()

	in, s := newTestInstaller(t, srv)
	// Occupy the active-link path with a directory so Store.Use fails
	// after the version itself is installed and staged into place.
	if err := os.MkdirAll(s.ActiveLink(), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	err := in.Install(context.Background(), version, Options{Use: true})
	var actErr *ActivationError
	if !errors.As(err, &actErr) {
		t.Fatalf("expected an ActivationError, got %v", err)
	}
	if actErr.Version != version {
		t.Fatalf("ActivationError.Version = %q, want %q", actErr.Version, version)
	}
	installed, isErr := s.IsInstalled(version)
	if isErr != nil {
		t.Fatalf("IsInstalled: %v", isErr)
	}
	if !installed {
		t.Fatal("version should remain installed when only activation fails")
	}
}

func TestInstallAlreadyInstalledIsNoop(t *testing.T) {
	version := "4.22.19"
	tarball := buildFakeTarball(t, "binary-contents")
	srv := newTestServer(t, &testServer{
		version:      version,
		tarball:      tarball,
		artifactName: "openshift-install-linux-" + version + ".tar.gz",
	})
	defer srv.Close()

	in, s := newTestInstaller(t, srv)
	if err := in.Install(context.Background(), version, Options{}); err != nil {
		t.Fatalf("first Install: %v", err)
	}

	// Shut the server down: a second install call must not hit the network.
	srv.Close()
	if err := in.Install(context.Background(), version, Options{Use: true}); err != nil {
		t.Fatalf("second Install (noop) should not error: %v", err)
	}
	current, err := s.Current()
	if err != nil {
		t.Fatalf("Current: %v", err)
	}
	if current != version {
		t.Fatalf("Current() = %q, want %q", current, version)
	}
}
