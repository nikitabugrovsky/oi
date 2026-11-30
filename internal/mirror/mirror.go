// Package mirror talks to the OpenShift client mirror (or a compatible
// internal mirror) to discover openshift-install releases and download
// them.
package mirror

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nikitabugrovsky/oi/internal/semverutil"
)

// DefaultBaseURL is the public OpenShift client mirror.
const DefaultBaseURL = "https://mirror.openshift.com/pub/openshift-v4/clients/ocp/"

// CIArtifactsBaseURL hosts pre-release/engineering build artifacts
// published by OpenShift's CI release-controller (the host linked by the
// "Download the installer" button on release pages there). It happens to
// use the same directory layout and sha256sum.txt format as DefaultBaseURL,
// but carries unsupported engineering-candidate (-ec.N) and nightly builds
// not found on the public mirror. See the --source ci flag.
const CIArtifactsBaseURL = "https://openshift-release-artifacts.apps.ci.l2s4.p1.openshiftapps.com/"

// defaultReleaseControllerBaseURL serves the human-facing release pages
// that link to CIArtifactsBaseURL. It's used as a fallback when a guessed
// CIArtifactsBaseURL path 404s, by scraping the page's real download link
// instead of assuming the convention still holds.
const defaultReleaseControllerBaseURL = "https://openshift-release.apps.ci.l2s4.p1.openshiftapps.com/"

// hrefRE extracts the target of an anchor tag from an Apache-style
// (or compatible) HTML directory listing, e.g. <a href="4.22.19/">.
var hrefRE = regexp.MustCompile(`<a\s+href="([^"]+)"`)

// versionDirRE matches plain OpenShift version directory names such as
// "4.22.19" or "4.17.0-rc.3", and excludes channel aliases like "latest",
// "stable", "fast-4.16", "candidate-4.22", "eus-4.14", as well as
// timestamped nightly/CI directories like "4.12.0-0.nightly-2026-01-30-..."
// (which contain hyphens beyond a single dotted prerelease field).
var versionDirRE = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`)

// downloadLinkRE extracts the href of a release-controller page's
// "Download the installer" link.
var downloadLinkRE = regexp.MustCompile(`<a href="([^"]+)">Download the installer</a>`)

// streamLinkRE finds the release-controller's top-level "X-dev-preview" and
// "X-stable" streams from its index page, via each stream section's "Full
// list with upgrade graph" link. These streams' full-list pages are the
// authoritative record of accepted releases; unlike that, per-minor
// "-0.ci"/"-0.nightly" streams (continuous, unnamed builds) are not
// included.
var streamLinkRE = regexp.MustCompile(`href="/releasestream/(\d+-(?:dev-preview|stable))">Full list`)

// streamRowRE extracts a (tag, phase) pair from a row of a release-
// controller stream's full-list page
// (https://.../releasestream/<stream>), e.g.:
//
//	<a ... href="/releasestream/4-stable/release/4.22.19">4.22.19</a></td>
//	<td class="text-success">Accepted</td>
//
// The phase cell's opening tag sometimes carries extra attributes (e.g. a
// title explaining a manual "Accepted*" override), so its attributes
// aren't matched strictly, and the phase word is captured without
// requiring the trailing "*" some manually-accepted rows have.
var streamRowRE = regexp.MustCompile(`href="/releasestream/[^"]+/release/([^"]+)">[^<]*</a></td>\s*<td[^>]*>([A-Za-z]+)`)

// knownCIStreams is used if discovering streams from the release-controller
// index page fails, so a transient parsing hiccup doesn't make --source ci
// list-remote come back empty.
var knownCIStreams = []string{"4-dev-preview", "4-stable", "5-dev-preview", "5-stable"}

// errNotFound marks a 404 response so callers can tell "nothing there" apart
// from other failures (and decide whether a fallback lookup makes sense).
var errNotFound = errors.New("not found")

// Client fetches release metadata and artifacts from an OpenShift client
// mirror.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client

	// ReleaseControllerBaseURL is used for the release-controller fallback
	// lookup described on CIArtifactsBaseURL. Overridable for testing.
	ReleaseControllerBaseURL string

	// allowFallback enables the release-controller fallback lookup when a
	// guessed artifact URL 404s. It is set automatically for the CI
	// artifacts host — whose flat directory layout sometimes doesn't hold —
	// and stays off for every other mirror, so a disconnected/internal
	// mirror configured via --mirror-url never silently reaches out to a
	// public host. Overridable for testing.
	allowFallback bool

	mu            sync.Mutex
	resolvedBases map[string]string // version -> fallback base URL, once resolved
}

// metadataTimeout bounds requests for listings, checksum files, and size
// probes, so a mirror that accepts a connection but never responds can't
// hang the CLI indefinitely. Archive downloads are deliberately not
// subject to it: they stream under the caller's context and may
// legitimately take a long time. Overridable in tests.
var metadataTimeout = 30 * time.Second

func withMetadataTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, metadataTimeout)
}

// checkSecureCredentials returns an error when u would send credential
// userinfo — which net/http converts into HTTP Basic authentication —
// over a non-HTTPS connection where a network observer could read it.
// Anonymous HTTP access (e.g. internal mirrors) remains allowed.
func checkSecureCredentials(u *url.URL) error {
	if u.User != nil && u.Scheme != "https" {
		return fmt.Errorf("refusing to send credentials to %s over HTTP; use HTTPS", u.Host)
	}
	return nil
}

// redactURL strips credential userinfo from rawURL so mirror passwords
// never leak into error messages and logs.
func redactURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	if u.User != nil {
		u.User = url.User("redacted")
	}
	return u.String()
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
		BaseURL: baseURL,
		HTTPClient: &http.Client{
			// Defense in depth: never follow a redirect that would
			// send credential userinfo over a non-HTTPS connection.
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return checkSecureCredentials(req.URL)
			},
		},
		ReleaseControllerBaseURL: defaultReleaseControllerBaseURL,
		allowFallback:            baseURL == CIArtifactsBaseURL,
		resolvedBases:            make(map[string]string),
	}
}

func (c *Client) get(ctx context.Context, rawURL string) (*http.Response, error) {
	if u, err := url.Parse(rawURL); err == nil {
		if err := checkSecureCredentials(u); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetching %s: %w", redactURL(rawURL), err)
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("fetching %s: %w", redactURL(rawURL), errNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("fetching %s: unexpected status %s", redactURL(rawURL), resp.Status)
	}
	return resp, nil
}

// baseFor returns the directory URL (with trailing slash) to use for a
// version's artifacts: normally BaseURL+version+"/", but a previously
// resolved fallback location if one was learned for this version.
func (c *Client) baseFor(version string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if base, ok := c.resolvedBases[version]; ok {
		return base
	}
	return c.BaseURL + version + "/"
}

func (c *Client) rememberFallback(version, base string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolvedBases[version] = base
}

// getArtifact fetches a per-version artifact file (the tarball or
// sha256sum.txt), transparently resolving and retrying once via the
// release-controller fallback if the guessed URL 404s. The fallback is
// only used for sources that opted into it (the CI artifacts host);
// custom mirrors fail with the original missing-artifact error instead
// of silently reaching out to a public host.
func (c *Client) getArtifact(ctx context.Context, version, filename string) (*http.Response, error) {
	fullURL := c.baseFor(version) + filename
	resp, err := c.get(ctx, fullURL)
	if err == nil {
		return resp, nil
	}
	if !errors.Is(err, errNotFound) || !c.allowFallback {
		return nil, err
	}

	base, resolveErr := c.resolveFallbackBase(ctx, version)
	if resolveErr != nil {
		return nil, fmt.Errorf("%w (release-controller fallback also failed: %v)", err, resolveErr)
	}
	c.rememberFallback(version, base)

	resp, err = c.get(ctx, base+filename)
	if err != nil {
		return nil, fmt.Errorf("%w (after resolving via release-controller)", err)
	}
	return resp, nil
}

// candidateStreams returns the release-controller stream names plausible
// for version's major line (e.g. "4.23.0-ec.1" -> "4-dev-preview",
// "4-stable"), most-likely-to-have-it first.
func candidateStreams(version string) []string {
	major := version
	if i := strings.Index(version, "."); i >= 0 {
		major = version[:i]
	}
	return []string{major + "-dev-preview", major + "-stable"}
}

// resolveFallbackBase asks the release-controller UI where version's
// artifacts actually live, by checking its release page for each plausible
// stream and scraping the real "Download the installer" link, rather than
// assuming CIArtifactsBaseURL's directory convention still holds.
func (c *Client) resolveFallbackBase(ctx context.Context, version string) (string, error) {
	ctx, cancel := withMetadataTimeout(ctx)
	defer cancel()

	streams := candidateStreams(version)
	var errs []string
	for _, stream := range streams {
		pageURL := c.ReleaseControllerBaseURL + "releasestream/" + stream + "/release/" + version
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
		if err != nil {
			return "", err
		}
		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", stream, err))
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			errs = append(errs, fmt.Sprintf("%s: status %s", stream, resp.Status))
			continue
		}
		if readErr != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", stream, readErr))
			continue
		}

		m := downloadLinkRE.FindStringSubmatch(string(body))
		if m == nil {
			errs = append(errs, fmt.Sprintf("%s: no download link found on page", stream))
			continue
		}
		base := m[1]
		if !strings.HasSuffix(base, "/") {
			base += "/"
		}
		return base, nil
	}
	return "", fmt.Errorf("checked streams [%s]: %s", strings.Join(streams, ", "), strings.Join(errs, "; "))
}

// ListVersions returns every exact OpenShift version folder advertised by
// the mirror (channel aliases such as "latest" or "fast-4.16" are
// excluded), sorted newest first.
func (c *Client) ListVersions(ctx context.Context) ([]string, error) {
	ctx, cancel := withMetadataTimeout(ctx)
	defer cancel()

	resp, err := c.get(ctx, c.BaseURL)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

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

// ListCIReleases returns every Accepted release tag from the release-
// controller's "X-dev-preview" and "X-stable" streams, sorted newest first.
//
// Unlike CIArtifactsBaseURL's flat artifact-cache directory (which is just
// a pruned cache and can miss real releases or retain stale ones), these
// stream pages are the release-controller's authoritative, phase-labeled
// record of what was actually built and accepted.
func (c *Client) ListCIReleases(ctx context.Context) ([]string, error) {
	ctx, cancel := withMetadataTimeout(ctx)
	defer cancel()

	streams, err := c.discoverCIStreams(ctx)
	if err != nil {
		streams = knownCIStreams
	}

	seen := make(map[string]bool)
	var versions []string
	var errs []string
	for _, stream := range streams {
		releases, err := c.listStreamReleases(ctx, stream)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", stream, err))
			continue
		}
		for tag, phase := range releases {
			if phase != "Accepted" {
				continue
			}
			if !versionDirRE.MatchString(tag) || !semverutil.IsValid(tag) {
				continue
			}
			if seen[tag] {
				continue
			}
			seen[tag] = true
			versions = append(versions, tag)
		}
	}

	if len(versions) == 0 && len(errs) > 0 {
		return nil, fmt.Errorf("fetching CI release streams: %s", strings.Join(errs, "; "))
	}

	semverutil.SortDescending(versions)
	return versions, nil
}

// discoverCIStreams finds the release-controller's top-level "X-dev-preview"
// and "X-stable" stream names from its index page.
func (c *Client) discoverCIStreams(ctx context.Context) ([]string, error) {
	resp, err := c.get(ctx, c.ReleaseControllerBaseURL)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading release-controller index: %w", err)
	}

	seen := make(map[string]bool)
	var streams []string
	for _, m := range streamLinkRE.FindAllStringSubmatch(string(body), -1) {
		if seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		streams = append(streams, m[1])
	}
	if len(streams) == 0 {
		return nil, fmt.Errorf("no release streams found on %s", c.ReleaseControllerBaseURL)
	}
	return streams, nil
}

// listStreamReleases fetches and parses a single stream's full-list page.
func (c *Client) listStreamReleases(ctx context.Context, stream string) (map[string]string, error) {
	url := c.ReleaseControllerBaseURL + "releasestream/" + stream
	resp, err := c.get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", url, err)
	}
	return ParseStreamReleases(string(body)), nil
}

// ParseStreamReleases extracts tag -> phase ("Accepted", "Rejected", ...)
// pairs from a release-controller stream's full-list page
// (https://.../releasestream/<stream>). It is exported for testing against
// fixture data and is independent of any network access.
func ParseStreamReleases(html string) map[string]string {
	releases := make(map[string]string)
	for _, m := range streamRowRE.FindAllStringSubmatch(html, -1) {
		releases[m[1]] = m[2]
	}
	return releases
}

// Checksums fetches and parses sha256sum.txt for a version, returning a map
// from artifact filename to its expected lowercase hex sha256 digest.
func (c *Client) Checksums(ctx context.Context, version string) (map[string]string, error) {
	ctx, cancel := withMetadataTimeout(ctx)
	defer cancel()

	resp, err := c.getArtifact(ctx, version, "sha256sum.txt")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	sums, err := ParseChecksums(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("parsing checksums for %s: %w", version, err)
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

// ArtifactURL returns the full download URL for a version/target, using any
// previously resolved release-controller fallback location for version.
func (c *Client) ArtifactURL(version string, t Target) (string, error) {
	name, err := ArtifactName(version, t)
	if err != nil {
		return "", err
	}
	return c.baseFor(version) + name, nil
}

// head issues a HEAD request and reports the response's status and
// Content-Length.
func (c *Client) head(ctx context.Context, rawURL string) (status int, size int64, err error) {
	if u, parseErr := url.Parse(rawURL); parseErr == nil {
		if err := checkSecureCredentials(u); err != nil {
			return 0, -1, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return 0, -1, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return 0, -1, err
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, resp.ContentLength, nil
}

// ArtifactSize returns the Content-Length the mirror reports for a
// version/target's tarball via HTTP HEAD, or -1 if it's unknown (the
// mirror doesn't report one, HEAD isn't supported, or the lookup failed
// even after a release-controller fallback attempt). A failure here is
// never fatal to callers; it only affects progress reporting.
func (c *Client) ArtifactSize(ctx context.Context, version string, t Target) (int64, error) {
	// A stalled mirror must not delay the download itself: this probe is
	// bounded by the metadata timeout, and any failure (including the
	// timeout expiring) simply reports an unknown size.
	ctx, cancel := withMetadataTimeout(ctx)
	defer cancel()

	name, err := ArtifactName(version, t)
	if err != nil {
		return -1, err
	}

	status, size, err := c.head(ctx, c.baseFor(version)+name)
	if err == nil && status == http.StatusOK && size >= 0 {
		return size, nil
	}
	if err != nil || status != http.StatusNotFound || !c.allowFallback {
		return -1, nil
	}

	// Resolve the fallback without remembering it: this is only a
	// progress probe, and it must never influence which source the
	// actual download uses. The download resolves (and caches) the
	// fallback itself if its own GET legitimately 404s.
	base, resolveErr := c.resolveFallbackBase(ctx, version)
	if resolveErr != nil {
		return -1, nil
	}

	status, size, err = c.head(ctx, base+name)
	if err == nil && status == http.StatusOK && size >= 0 {
		return size, nil
	}
	return -1, nil
}

// Download streams the openshift-install tarball for version/target to w,
// returning the number of bytes written.
func (c *Client) Download(ctx context.Context, version string, t Target, w io.Writer) (int64, error) {
	name, err := ArtifactName(version, t)
	if err != nil {
		return 0, err
	}
	resp, err := c.getArtifact(ctx, version, name)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	return io.Copy(w, resp.Body)
}
