package mirror

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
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

func TestParseChecksums(t *testing.T) {
	f, err := os.Open("testdata/sha256sum.txt")
	if err != nil {
		t.Fatalf("opening fixture: %v", err)
	}
	defer f.Close()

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
		w.Write([]byte(`<a href="` + version + `/">` + version + `/</a> <a href="latest/">latest/</a>`))
	})
	mux.HandleFunc("/ocp/"+version+"/sha256sum.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(checksumLine))
	})
	mux.HandleFunc("/ocp/"+version+"/openshift-install-linux-"+version+".tar.gz", func(w http.ResponseWriter, r *http.Request) {
		w.Write(tarball)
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
