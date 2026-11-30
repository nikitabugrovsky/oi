package mirror

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseVersionIndex(t *testing.T) {
	data, err := os.ReadFile("testdata/ocp_index.html")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}

	versions := ParseVersionIndex(string(data))
	if len(versions) == 0 {
		t.Fatal("expected at least one version, got none")
	}

	seen := make(map[string]bool, len(versions))
	for _, v := range versions {
		if seen[v] {
			t.Errorf("duplicate version %q in result", v)
		}
		seen[v] = true
	}

	mustContain := []string{"4.1.0", "4.22.19", "4.10.0-rc.0"}
	for _, want := range mustContain {
		if !seen[want] {
			t.Errorf("expected %q in parsed versions", want)
		}
	}

	mustExclude := []string{"latest", "stable", "fast-4.16", "candidate-4.22", "eus-4.14", ".."}
	for _, bad := range mustExclude {
		if seen[bad] {
			t.Errorf("channel alias %q should have been excluded", bad)
		}
	}
}

func TestParseVersionIndexCIArtifactsHost(t *testing.T) {
	data, err := os.ReadFile("testdata/ci_index.html")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}

	versions := ParseVersionIndex(string(data))
	seen := make(map[string]bool, len(versions))
	for _, v := range versions {
		seen[v] = true
	}

	mustContain := []string{"4.11.16", "4.23.0-ec.1", "5.1.0-ec.1"}
	for _, want := range mustContain {
		if !seen[want] {
			t.Errorf("expected %q in parsed CI versions", want)
		}
	}

	// Timestamped nightly/CI builds contain extra hyphens beyond a single
	// dotted prerelease field and must stay excluded.
	for _, v := range versions {
		if strings.Contains(v, "nightly") || strings.Contains(v, ".ci-") {
			t.Errorf("nightly/CI build %q should have been excluded", v)
		}
	}
}

func TestParseStreamReleases(t *testing.T) {
	data, err := os.ReadFile("testdata/rc_stream_4-stable.html")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}

	releases := ParseStreamReleases(string(data))

	want := map[string]string{
		"4.22.19": "Accepted",
		// These two were the exact releases found missing from the flat
		// CI artifacts-cache directory listing; regressing their parsing
		// here would silently reintroduce that bug.
		"4.21.39": "Accepted",
		"4.20.43": "Accepted",
		"4.14.47": "Rejected",
	}
	for tag, phase := range want {
		if got := releases[tag]; got != phase {
			t.Errorf("releases[%q] = %q, want %q", tag, got, phase)
		}
	}
}

func TestParseStreamReleasesManuallyAccepted(t *testing.T) {
	data, err := os.ReadFile("testdata/rc_stream_4-dev-preview.html")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}

	releases := ParseStreamReleases(string(data))

	// 4.23.0-ec.0's Phase cell has an extra "title" attribute and the
	// literal text "Accepted*" (manually accepted); both must still parse
	// as plain "Accepted".
	if got := releases["4.23.0-ec.0"]; got != "Accepted" {
		t.Errorf(`releases["4.23.0-ec.0"] = %q, want "Accepted"`, got)
	}
	if got := releases["4.23.0-ec.1"]; got != "Accepted" {
		t.Errorf(`releases["4.23.0-ec.1"] = %q, want "Accepted"`, got)
	}
}

func TestDiscoverCIStreams(t *testing.T) {
	data, err := os.ReadFile("testdata/rc_index.html")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(data)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := New(DefaultBaseURL)
	c.ReleaseControllerBaseURL = srv.URL + "/"

	streams, err := c.discoverCIStreams(context.Background())
	if err != nil {
		t.Fatalf("discoverCIStreams: %v", err)
	}

	want := []string{"5-dev-preview", "5-stable", "4-dev-preview", "4-stable"}
	if len(streams) != len(want) {
		t.Fatalf("discoverCIStreams = %v, want %v", streams, want)
	}
	gotSet := make(map[string]bool, len(streams))
	for _, s := range streams {
		gotSet[s] = true
	}
	for _, w := range want {
		if !gotSet[w] {
			t.Errorf("expected stream %q to be discovered", w)
		}
	}
	// Per-minor "-0.ci"/"-0.nightly" streams are noise, not meaningful
	// install candidates, and must be excluded.
	for _, bad := range []string{"5.2.0-0.ci", "4.23.0-0.nightly"} {
		if gotSet[bad] {
			t.Errorf("stream %q should not have been discovered", bad)
		}
	}
}

func TestClientListCIReleases(t *testing.T) {
	stableHTML, err := os.ReadFile("testdata/rc_stream_4-stable.html")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	devPreviewHTML, err := os.ReadFile("testdata/rc_stream_4-dev-preview.html")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	indexHTML, err := os.ReadFile("testdata/rc_index.html")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	// Only two of the four discovered streams are actually served; the
	// client must tolerate the other two failing (e.g. 404) without
	// losing the releases found elsewhere. The index is registered on
	// the exact-root pattern so unserved stream paths really do 404
	// instead of falling into a "/" catch-all.
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(indexHTML)
	})
	mux.HandleFunc("/releasestream/4-stable", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(stableHTML)
	})
	mux.HandleFunc("/releasestream/4-dev-preview", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(devPreviewHTML)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := New(DefaultBaseURL)
	c.ReleaseControllerBaseURL = srv.URL + "/"

	versions, err := c.ListCIReleases(context.Background())
	if err != nil {
		t.Fatalf("ListCIReleases: %v", err)
	}

	want := []string{"4.23.0-ec.1", "4.23.0-ec.0", "4.22.19", "4.21.39", "4.20.43"}
	if len(versions) != len(want) {
		t.Fatalf("ListCIReleases = %v, want %v", versions, want)
	}
	for i := range want {
		if versions[i] != want[i] {
			t.Fatalf("ListCIReleases = %v, want %v (sorted newest first)", versions, want)
		}
	}

	for _, v := range versions {
		if v == "4.14.47" {
			t.Error("Rejected release 4.14.47 should have been excluded")
		}
	}
}

func TestClientListCIReleasesFallsBackToKnownStreamsOnDiscoveryFailure(t *testing.T) {
	stableHTML, err := os.ReadFile("testdata/rc_stream_4-stable.html")
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}

	mux := http.NewServeMux()
	// Root index 404s, so stream discovery fails and the client must fall
	// back to knownCIStreams instead of returning nothing.
	mux.HandleFunc("/releasestream/4-stable", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(stableHTML)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := New(DefaultBaseURL)
	c.ReleaseControllerBaseURL = srv.URL + "/"

	versions, err := c.ListCIReleases(context.Background())
	if err != nil {
		t.Fatalf("ListCIReleases: %v", err)
	}
	found := false
	for _, v := range versions {
		if v == "4.22.19" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected 4.22.19 from the known-streams fallback, got %v", versions)
	}
}

func TestParseChecksums(t *testing.T) {
	f, err := os.Open("testdata/sha256sum.txt")
	if err != nil {
		t.Fatalf("opening fixture: %v", err)
	}
	defer func() { _ = f.Close() }()

	sums, err := ParseChecksums(f)
	if err != nil {
		t.Fatalf("ParseChecksums: %v", err)
	}

	sum, ok := sums["openshift-install-linux-4.22.19.tar.gz"]
	if !ok {
		t.Fatal("expected checksum for openshift-install-linux-4.22.19.tar.gz")
	}
	if len(sum) != 64 {
		t.Errorf("expected a 64-char hex digest, got %q", sum)
	}
}

func TestArtifactName(t *testing.T) {
	cases := []struct {
		target  Target
		want    string
		wantErr bool
	}{
		{Target{"linux", "amd64"}, "openshift-install-linux-4.22.19.tar.gz", false},
		{Target{"linux", "arm64"}, "openshift-install-linux-arm64-4.22.19.tar.gz", false},
		{Target{"darwin", "amd64"}, "openshift-install-mac-4.22.19.tar.gz", false},
		{Target{"darwin", "arm64"}, "openshift-install-mac-arm64-4.22.19.tar.gz", false},
		{Target{"windows", "amd64"}, "", true},
		{Target{"linux", "ppc64le"}, "", true},
	}
	for _, c := range cases {
		got, err := ArtifactName("4.22.19", c.target)
		if c.wantErr {
			if err == nil {
				t.Errorf("ArtifactName(%v) expected error, got nil", c.target)
			}
			continue
		}
		if err != nil {
			t.Errorf("ArtifactName(%v) unexpected error: %v", c.target, err)
			continue
		}
		if got != c.want {
			t.Errorf("ArtifactName(%v) = %q, want %q", c.target, got, c.want)
		}
	}
}

// buildFakeTarball returns a gzipped tarball containing an
// openshift-install binary with the given contents, plus a README, mimicking
// the real mirror's flat layout.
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
		if err := tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(contents)),
		}); err != nil {
			t.Fatalf("writing tar header: %v", err)
		}
		if _, err := tw.Write([]byte(contents)); err != nil {
			t.Fatalf("writing tar contents: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("closing tar writer: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("closing gzip writer: %v", err)
	}
	return buf.Bytes()
}

func TestClientListVersionsAndDownload(t *testing.T) {
	const version = "4.22.19"
	const binaryContents = "#!/bin/sh\necho fake-openshift-install\n"
	tarball := buildFakeTarball(t, binaryContents)
	sum := sha256.Sum256(tarball)
	checksumLine := hex.EncodeToString(sum[:]) + "  openshift-install-linux-" + version + ".tar.gz\n"

	mux := http.NewServeMux()
	mux.HandleFunc("/ocp/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<a href="` + version + `/">` + version + `/</a> <a href="latest/">latest/</a>`))
	})
	mux.HandleFunc("/ocp/"+version+"/sha256sum.txt", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(checksumLine))
	})
	mux.HandleFunc("/ocp/"+version+"/openshift-install-linux-"+version+".tar.gz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(tarball)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := New(srv.URL + "/ocp/")

	versions, err := c.ListVersions(context.Background())
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 1 || versions[0] != version {
		t.Fatalf("ListVersions = %v, want [%s]", versions, version)
	}

	sums, err := c.Checksums(context.Background(), version)
	if err != nil {
		t.Fatalf("Checksums: %v", err)
	}
	if sums["openshift-install-linux-"+version+".tar.gz"] == "" {
		t.Fatal("expected a checksum entry")
	}

	var downloaded bytes.Buffer
	n, err := c.Download(context.Background(), version, Target{"linux", "amd64"}, &downloaded)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if n != int64(len(tarball)) || !bytes.Equal(downloaded.Bytes(), tarball) {
		t.Fatalf("Download returned unexpected bytes (n=%d, want %d)", n, len(tarball))
	}
}

// TestClientReleaseControllerFallback simulates a version whose artifacts
// don't live at the guessed <BaseURL>/<version>/ location (the guessed URL
// 404s), forcing the client to scrape the release-controller's "Download
// the installer" link to find the real location instead.
func TestClientReleaseControllerFallback(t *testing.T) {
	const version = "4.23.0-ec.1"
	const binaryContents = "#!/bin/sh\necho fake-openshift-install\n"
	tarball := buildFakeTarball(t, binaryContents)
	sum := sha256.Sum256(tarball)
	artifactName := "openshift-install-linux-" + version + ".tar.gz"
	checksumLine := hex.EncodeToString(sum[:]) + "  " + artifactName + "\n"

	// The "real" artifacts live at a path the client wouldn't guess on its
	// own: /actual-location/<version>/... rather than /<version>/...
	artifactsMux := http.NewServeMux()
	artifactsMux.HandleFunc("/actual-location/"+version+"/sha256sum.txt", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(checksumLine))
	})
	artifactsMux.HandleFunc("/actual-location/"+version+"/"+artifactName, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(tarball)
	})
	artifactsSrv := httptest.NewServer(artifactsMux)
	defer artifactsSrv.Close()

	var requestedPages []string
	rcMux := http.NewServeMux()
	rcMux.HandleFunc("/releasestream/4-dev-preview/release/"+version, func(w http.ResponseWriter, r *http.Request) {
		requestedPages = append(requestedPages, r.URL.Path)
		_, _ = fmt.Fprintf(w, `<a href="%s/actual-location/%s">Download the installer</a>`, artifactsSrv.URL, version)
	})
	rcSrv := httptest.NewServer(rcMux)
	defer rcSrv.Close()

	// BaseURL deliberately points somewhere with nothing at <version>/, so
	// every direct request 404s and the fallback must kick in.
	c := New(artifactsSrv.URL + "/wrong-base/")
	c.ReleaseControllerBaseURL = rcSrv.URL + "/"
	c.allowFallback = true // the CI source opts in; custom mirrors don't

	sums, err := c.Checksums(context.Background(), version)
	if err != nil {
		t.Fatalf("Checksums: %v", err)
	}
	if sums[artifactName] == "" {
		t.Fatal("expected a checksum entry after fallback resolution")
	}
	if len(requestedPages) != 1 {
		t.Fatalf("expected exactly one release-controller page request, got %v", requestedPages)
	}

	// A second call for the same version must reuse the cached fallback
	// base rather than hitting the release-controller again.
	var downloaded bytes.Buffer
	n, err := c.Download(context.Background(), version, Target{"linux", "amd64"}, &downloaded)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if n != int64(len(tarball)) || !bytes.Equal(downloaded.Bytes(), tarball) {
		t.Fatalf("Download returned unexpected bytes (n=%d, want %d)", n, len(tarball))
	}
	if len(requestedPages) != 1 {
		t.Fatalf("expected the fallback resolution to be cached, got %d release-controller requests", len(requestedPages))
	}
}

func TestClientReleaseControllerFallbackAllStreams404(t *testing.T) {
	const version = "9.9.9-ec.1"

	rcMux := http.NewServeMux()
	rcMux.HandleFunc("/releasestream/9-dev-preview/release/"+version, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	rcMux.HandleFunc("/releasestream/9-stable/release/"+version, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	rcSrv := httptest.NewServer(rcMux)
	defer rcSrv.Close()

	artifactsSrv := httptest.NewServer(http.NewServeMux()) // nothing served, everything 404s
	defer artifactsSrv.Close()

	c := New(artifactsSrv.URL + "/")
	c.ReleaseControllerBaseURL = rcSrv.URL + "/"
	c.allowFallback = true

	_, err := c.Checksums(context.Background(), version)
	if err == nil {
		t.Fatal("expected an error when both the guess and the fallback fail")
	}
}

func TestFallbackDisabledForCustomMirrors(t *testing.T) {
	const version = "4.22.19"

	// A release controller that would happily hand out a fallback
	// location; it must never be contacted for a custom mirror.
	var rcRequests int
	rcMux := http.NewServeMux()
	rcMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		rcRequests++
		_, _ = fmt.Fprintf(w, `<a href="http://elsewhere.example/actual-location">Download the installer</a>`)
	})
	rcSrv := httptest.NewServer(rcMux)
	t.Cleanup(rcSrv.Close)

	// The custom mirror has nothing for this version.
	mirrorSrv := httptest.NewServer(http.NewServeMux())
	t.Cleanup(mirrorSrv.Close)

	c := New(mirrorSrv.URL + "/")
	c.ReleaseControllerBaseURL = rcSrv.URL + "/"

	_, err := c.Checksums(context.Background(), version)
	if err == nil {
		t.Fatal("expected an error when the custom mirror has no checksums")
	}
	if !errors.Is(err, errNotFound) {
		t.Fatalf("expected the original missing-artifact error, got: %v", err)
	}
	if rcRequests != 0 {
		t.Fatalf("custom mirror must not fall back to the public release controller (got %d requests)", rcRequests)
	}
}

func TestArtifactSizeProbeDoesNotChangeDownloadSource(t *testing.T) {
	const version = "4.22.19"
	target := Target{OS: "linux", Arch: "amd64"}
	name, err := ArtifactName(version, target)
	if err != nil {
		t.Fatalf("ArtifactName: %v", err)
	}
	tarball := []byte("fake tarball bytes")

	// The primary mirror rejects HEAD (e.g. a misconfigured proxy) but
	// serves the archive over GET just fine.
	var primaryGETs, fallbackGETs int
	primaryMux := http.NewServeMux()
	primaryMux.HandleFunc("/"+version+"/"+name, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		primaryGETs++
		_, _ = w.Write(tarball)
	})
	primarySrv := httptest.NewServer(primaryMux)
	t.Cleanup(primarySrv.Close)

	// The fallback host would also serve the archive; the progress probe
	// may consult it, but the download itself must not be redirected
	// there while the primary GET works.
	fallbackMux := http.NewServeMux()
	fallbackMux.HandleFunc("/actual-location/"+version+"/"+name, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(tarball)))
			return
		}
		fallbackGETs++
		_, _ = w.Write(tarball)
	})
	fallbackSrv := httptest.NewServer(fallbackMux)
	t.Cleanup(fallbackSrv.Close)

	rcMux := http.NewServeMux()
	rcMux.HandleFunc("/releasestream/4-dev-preview/release/"+version, func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `<a href="%s/actual-location/%s">Download the installer</a>`, fallbackSrv.URL, version)
	})
	rcSrv := httptest.NewServer(rcMux)
	t.Cleanup(rcSrv.Close)

	c := New(primarySrv.URL + "/")
	c.ReleaseControllerBaseURL = rcSrv.URL + "/"
	c.allowFallback = true

	// The size probe resolves the fallback (only the fallback answers
	// HEAD) and must report the size without caching that resolution.
	size, err := c.ArtifactSize(context.Background(), version, target)
	if err != nil || size != int64(len(tarball)) {
		t.Fatalf("ArtifactSize = %d, %v; want %d, nil", size, err, len(tarball))
	}

	// The download must still stream from the primary mirror.
	var downloaded bytes.Buffer
	n, err := c.Download(context.Background(), version, target, &downloaded)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if n != int64(len(tarball)) || !bytes.Equal(downloaded.Bytes(), tarball) {
		t.Fatalf("Download returned unexpected bytes (n=%d, want %d)", n, len(tarball))
	}
	if primaryGETs != 1 {
		t.Fatalf("expected exactly one GET to the primary mirror, got %d", primaryGETs)
	}
	if fallbackGETs != 0 {
		t.Fatalf("the progress probe changed the download source (%d GETs to the fallback)", fallbackGETs)
	}
}

func TestClientUnsupportedTarget(t *testing.T) {
	c := New("")
	_, err := c.ArtifactURL("4.22.19", Target{"windows", "amd64"})
	if err == nil {
		t.Fatal("expected an error for an unsupported target")
	}
	if !strings.Contains(err.Error(), "unsupported platform") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestCredentialsOverHTTPRejected(t *testing.T) {
	// The URL points at an unroutable address: the security check must
	// fire before any connection is attempted, so the test never needs
	// the network.
	c := New("http://user:supersecret@mirror.example.invalid/ocp/")

	_, err := c.ListVersions(context.Background())
	if err == nil {
		t.Fatal("expected an error for credential-bearing HTTP mirror URL")
	}
	if !strings.Contains(err.Error(), "use HTTPS") {
		t.Fatalf("unexpected error: %v", err)
	}
	// The password must not leak into the error.
	if strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("error message leaks credentials: %v", err)
	}
}

func TestErrorMessagesRedactCredentials(t *testing.T) {
	// A connection failure against a credentialed HTTPS URL must not
	// echo the password back in the error. (HTTP URLs with credentials
	// are rejected outright before any connection is attempted.)
	c := New("https://user:supersecret@127.0.0.1:1/ocp/")
	_, err := c.ListVersions(context.Background())
	if err == nil {
		t.Fatal("expected a connection error")
	}
	if strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("error message leaks credentials: %v", err)
	}
	if !strings.Contains(err.Error(), "redacted") {
		t.Fatalf("expected the URL to be redacted in: %v", err)
	}
}

func TestMetadataRequestsAreBounded(t *testing.T) {
	oldTimeout := metadataTimeout
	metadataTimeout = 50 * time.Millisecond
	t.Cleanup(func() { metadataTimeout = oldTimeout })

	block := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		<-block
	})
	srv := httptest.NewServer(mux)
	// Cleanup runs LIFO, so the handler must be unblocked by the
	// last-registered callback, which runs first — otherwise Close
	// would wait on the blocked handler forever.
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(block) })

	c := New(srv.URL + "/")

	start := time.Now()
	if _, err := c.ListVersions(context.Background()); err == nil {
		t.Fatal("expected the stalled listing to time out")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("ListVersions took %v; the metadata timeout was not applied", elapsed)
	}
}
