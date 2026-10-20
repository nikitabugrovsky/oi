// Package mirror talks to the OpenShift client mirror (or a compatible
// internal mirror) to discover openshift-install releases and download
// them.
package mirror

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/nbugrovs/oi-version/internal/semverutil"
)

// DefaultBaseURL is the public OpenShift client mirror.
const DefaultBaseURL = "https://mirror.openshift.com/pub/openshift-v4/clients/ocp/"

// hrefRE extracts the target of an anchor tag from an Apache-style
// (or compatible) HTML directory listing, e.g. <a href="4.22.19/">.
var hrefRE = regexp.MustCompile(`<a\s+href="([^"]+)"`)

// versionDirRE matches plain OpenShift version directory names such as
// "4.22.19" or "4.17.0-rc.3", and excludes channel aliases like "latest",
// "stable", "fast-4.16", "candidate-4.22", "eus-4.14".
var versionDirRE = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`)

// Client fetches release metadata and artifacts from an OpenShift client
// mirror.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
}

// New returns a Client pointed at baseURL. If baseURL is empty,
// DefaultBaseURL is used.
func New(baseURL string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}
	return &Client{
		BaseURL:    baseURL,
		HTTPClient: http.DefaultClient,
	}
}

func (c *Client) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetching %s: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("fetching %s: unexpected status %s", url, resp.Status)
	}
	return resp, nil
}

// ListVersions returns every exact OpenShift version folder advertised by
// the mirror (channel aliases such as "latest" or "fast-4.16" are
// excluded), sorted newest first.
func (c *Client) ListVersions(ctx context.Context) ([]string, error) {
	resp, err := c.get(ctx, c.BaseURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading directory listing: %w", err)
	}

	versions := ParseVersionIndex(string(body))
	semverutil.SortDescending(versions)
	return versions, nil
}

// ParseVersionIndex extracts valid OpenShift version directory names out of
// an HTML directory listing. It is exported for testing against fixture
// data and is independent of any network access.
func ParseVersionIndex(html string) []string {
	seen := make(map[string]bool)
	var versions []string
	for _, m := range hrefRE.FindAllStringSubmatch(html, -1) {
		href := strings.TrimSuffix(m[1], "/")
		if !versionDirRE.MatchString(href) {
			continue
		}
		if !semverutil.IsValid(href) {
			continue
		}
		if seen[href] {
			continue
		}
		seen[href] = true
		versions = append(versions, href)
	}
	return versions
}

// Checksums fetches and parses sha256sum.txt for a version, returning a map
// from artifact filename to its expected lowercase hex sha256 digest.
func (c *Client) Checksums(ctx context.Context, version string) (map[string]string, error) {
	url := c.BaseURL + version + "/sha256sum.txt"
	resp, err := c.get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	sums, err := ParseChecksums(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", url, err)
	}
	return sums, nil
}

// ParseChecksums parses the "<digest>  <filename>" lines produced by
// sha256sum into a filename -> digest map. Exported for testing.
func ParseChecksums(r io.Reader) (map[string]string, error) {
	sums := make(map[string]string)
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		sums[fields[1]] = strings.ToLower(fields[0])
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return sums, nil
}

// Target identifies an OS/architecture pair we know how to fetch
// openshift-install for.
type Target struct {
	OS   string // "linux" or "darwin" (runtime.GOOS values)
	Arch string // "amd64" or "arm64" (runtime.GOARCH values)
}

func (t Target) String() string {
	return t.OS + "-" + t.Arch
}

// ArtifactName returns the openshift-install tarball filename the mirror
// uses for the given version and target, or an error if the target isn't
// supported (openshift-install only ships for linux/mac on amd64/arm64).
func ArtifactName(version string, t Target) (string, error) {
	switch t.OS {
	case "linux":
		switch t.Arch {
		case "amd64":
			return fmt.Sprintf("openshift-install-linux-%s.tar.gz", version), nil
		case "arm64":
			return fmt.Sprintf("openshift-install-linux-arm64-%s.tar.gz", version), nil
		}
	case "darwin":
		switch t.Arch {
		case "amd64":
			return fmt.Sprintf("openshift-install-mac-%s.tar.gz", version), nil
		case "arm64":
			return fmt.Sprintf("openshift-install-mac-arm64-%s.tar.gz", version), nil
		}
	}
	return "", fmt.Errorf("unsupported platform %s/%s: openshift-install is only published for linux and darwin on amd64/arm64", t.OS, t.Arch)
}

// ArtifactURL returns the full download URL for a version/target.
func (c *Client) ArtifactURL(version string, t Target) (string, error) {
	name, err := ArtifactName(version, t)
	if err != nil {
		return "", err
	}
	return c.BaseURL + version + "/" + name, nil
}

// ArtifactSize returns the Content-Length the mirror reports for a
// version/target's tarball via HTTP HEAD, or -1 if the mirror doesn't
// report one (or HEAD isn't supported). A failure here is never fatal to
// callers; it only affects progress reporting.
func (c *Client) ArtifactSize(ctx context.Context, version string, t Target) (int64, error) {
	url, err := c.ArtifactURL(version, t)
	if err != nil {
		return -1, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return -1, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return -1, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength < 0 {
		return -1, nil
	}
	return resp.ContentLength, nil
}

// Download streams the openshift-install tarball for version/target to w,
// returning the number of bytes written.
func (c *Client) Download(ctx context.Context, version string, t Target, w io.Writer) (int64, error) {
	url, err := c.ArtifactURL(version, t)
	if err != nil {
		return 0, err
	}
	resp, err := c.get(ctx, url)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return io.Copy(w, resp.Body)
}
