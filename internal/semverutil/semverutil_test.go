package semverutil

import (
	"reflect"
	"testing"
)

func TestIsValid(t *testing.T) {
	cases := map[string]bool{
		"4.22.19":        true,
		"4.17.0-rc.3":    true,
		"4.1.0":          true,
		"latest":         false,
		"stable-4.16":    false,
		"candidate-4.22": false,
		"not-a-version":  false,
	}
	for in, want := range cases {
		if got := IsValid(in); got != want {
			t.Errorf("IsValid(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"4.22.19", "4.22.18", 1},
		{"4.9.0", "4.10.0", -1},
		{"4.22.0", "4.22.0", 0},
		{"4.17.0-rc.3", "4.17.0", -1},
		{"4.17.0-rc.3", "4.17.0-rc.2", 1},
	}
	for _, c := range cases {
		if got := Compare(c.a, c.b); sign(got) != sign(c.want) {
			t.Errorf("Compare(%q, %q) = %d, want sign %d", c.a, c.b, got, c.want)
		}
	}
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	default:
		return 0
	}
}

func TestSortDescending(t *testing.T) {
	versions := []string{"4.9.0", "4.22.19", "4.10.0", "4.22.1", "4.1.0"}
	SortDescending(versions)
	want := []string{"4.22.19", "4.22.1", "4.10.0", "4.9.0", "4.1.0"}
	if !reflect.DeepEqual(versions, want) {
		t.Errorf("SortDescending = %v, want %v", versions, want)
	}
}
