// Package semverutil provides OpenShift-version-aware semantic version
// helpers. OpenShift versions look like "4.22.19" or "4.17.0-rc.3" and do
// not carry a "v" prefix, so this package adapts golang.org/x/mod/semver
// (which requires one) to that format.
package semverutil

import (
	"sort"
	"strings"

	"golang.org/x/mod/semver"
)

// Canonicalize prepends "v" so the string can be fed to golang.org/x/mod/semver.
func canonical(version string) string {
	if strings.HasPrefix(version, "v") {
		return version
	}
	return "v" + version
}

// IsValid reports whether version is a syntactically valid semantic version.
func IsValid(version string) bool {
	return semver.IsValid(canonical(version))
}

// Compare returns -1, 0, or +1 comparing two OpenShift version strings,
// in the same sense as semver.Compare.
func Compare(a, b string) int {
	return semver.Compare(canonical(a), canonical(b))
}

// SortDescending sorts versions from newest to oldest in place.
func SortDescending(versions []string) {
	sort.Slice(versions, func(i, j int) bool {
		return Compare(versions[i], versions[j]) > 0
	})
}
