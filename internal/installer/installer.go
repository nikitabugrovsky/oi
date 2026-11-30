// Package installer downloads, verifies, and unpacks openshift-install
// releases into the store's layout.
package installer

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/nikitabugrovsky/oi/internal/mirror"
	"github.com/nikitabugrovsky/oi/internal/store"
)

const binaryName = "openshift-install"

// Installer ties a mirror client to a store.
type Installer struct {
	Mirror *mirror.Client
	Store  *store.Store
}

// New returns an Installer.
func New(m *mirror.Client, s *store.Store) *Installer {
	return &Installer{Mirror: m, Store: s}
}

// Options controls Install behavior.
type Options struct {
	// Use activates the version after a successful install.
	Use bool
	// SkipVerify disables sha256 verification. Verification is on by
	// default and should only be disabled for debugging or mirrors that
	// don't publish checksums.
	SkipVerify bool
	// Progress, if set, is called with the bytes downloaded so far and
	// the total size (negative or zero if unknown) as the download
	// proceeds, and once more with done=true carrying the final byte
	// count after the download completes.
	Progress func(downloaded, total int64, done bool)
}

// ActivationError reports that a version was installed successfully but
// could not be activated afterwards (Store.Use failed). The installation
// is kept on disk, so a later retry with "oi use <version>" can activate
// it without downloading again.
type ActivationError struct {
	Version string
	Err     error
}

func (e *ActivationError) Error() string {
	return fmt.Sprintf("installed %s but failed to activate it (retry with 'oi use %s'): %v", e.Version, e.Version, e.Err)
}

func (e *ActivationError) Unwrap() error { return e.Err }

// Install downloads, verifies, and unpacks a version, then installs the
// binary at <store>/versions/<target>/<version>/openshift-install. Nothing
// is left in a partial state if any step fails.
func (in *Installer) Install(ctx context.Context, version string, opts Options) error {
	installed, err := in.Store.IsInstalled(version)
	if err != nil {
		return err
	}
	if installed {
		if opts.Use {
			return in.Store.Use(version)
		}
		return nil
	}

	if err := in.Store.EnsureLayout(); err != nil {
		return err
	}

	artifactName, err := mirror.ArtifactName(version, in.Store.Target)
	if err != nil {
		return err
	}

	var expectedSum string
	if !opts.SkipVerify {
		sums, err := in.Mirror.Checksums(ctx, version)
		if err != nil {
			return fmt.Errorf("fetching checksums: %w", err)
		}
		sum, ok := sums[artifactName]
		if !ok {
			return fmt.Errorf("no checksum published for %s; use --skip-verify to install anyway", artifactName)
		}
		expectedSum = sum
	}

	tmpFile, err := os.CreateTemp("", "oi-*.tar.gz")
	if err != nil {
		return fmt.Errorf("creating temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	defer func() { _ = tmpFile.Close() }()

	hasher := sha256.New()
	var dest = io.MultiWriter(tmpFile, hasher)
	var total int64 = -1
	if opts.Progress != nil {
		// Best-effort: a failed HEAD just means progress reports lack a
		// known total, it never blocks the download itself.
		total, _ = in.Mirror.ArtifactSize(ctx, version, in.Store.Target)
		dest = &progressWriter{
			w:       dest,
			total:   total,
			onWrite: func(downloaded, ttl int64) { opts.Progress(downloaded, ttl, false) },
		}
	}

	n, err := in.Mirror.Download(ctx, version, in.Store.Target, dest)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", artifactName, err)
	}
	if opts.Progress != nil {
		// Emit the final byte count exactly once, including when the
		// total was unknown or the mirror under-reported it.
		opts.Progress(n, total, true)
	}

	if !opts.SkipVerify {
		actual := hex.EncodeToString(hasher.Sum(nil))
		if actual != expectedSum {
			return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", artifactName, expectedSum, actual)
		}
	}

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewinding download: %w", err)
	}

	// EnsureLayout above already created VersionsDir, so stage the
	// extraction right next to it and atomically rename into place.
	destDir := in.Store.VersionDir(version)
	stagingDir, err := os.MkdirTemp(in.Store.VersionsDir(), ".staging-*")
	if err != nil {
		return fmt.Errorf("creating staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(stagingDir) }()

	if err := extractBinary(tmpFile, stagingDir); err != nil {
		return fmt.Errorf("unpacking %s: %w", artifactName, err)
	}

	if err := os.Rename(stagingDir, destDir); err != nil {
		return fmt.Errorf("installing %s: %w", version, err)
	}

	if opts.Use {
		if err := in.Store.Use(version); err != nil {
			return &ActivationError{Version: version, Err: err}
		}
	}
	return nil
}

// extractBinary pulls the openshift-install entry out of the tar.gz read
// from r and writes it, executable, into destDir. The mirror's tarballs are
// flat (just "openshift-install" and "README.md"), but extraction tolerates
// a single nesting level defensively.
//
// The whole archive is consumed — remaining entries are drained and the
// gzip stream is read to EOF — before returning success: gzip.Reader.Close
// does not validate unread data, so with --skip-verify this is the only
// guard against publishing a binary out of a truncated archive.
func extractBinary(r io.Reader, destDir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("opening gzip stream: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	found := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("reading tar entry: %w", err)
		}
		if found || hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != binaryName {
			continue
		}

		out, err := os.OpenFile(filepath.Join(destDir, binaryName), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return fmt.Errorf("creating %s: %w", binaryName, err)
		}
		if _, err := io.Copy(out, tr); err != nil {
			_ = out.Close()
			return fmt.Errorf("writing %s: %w", binaryName, err)
		}
		if err := out.Close(); err != nil {
			return err
		}
		found = true
	}

	if !found {
		return fmt.Errorf("archive did not contain a %q entry", binaryName)
	}

	// Drain the rest of the gzip stream so its trailer (CRC32 and size)
	// is actually validated; a truncated or corrupt archive fails here.
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return fmt.Errorf("validating archive: %w", err)
	}
	return nil
}

type progressWriter struct {
	w          io.Writer
	downloaded int64
	total      int64
	onWrite    func(downloaded, total int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.downloaded += int64(n)
	p.onWrite(p.downloaded, p.total)
	return n, err
}
