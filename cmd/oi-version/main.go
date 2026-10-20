// Command oi-version manages installed versions of the openshift-install
// binary, downloading them from the OpenShift client mirror.
package main

import (
	"fmt"
	"os"

	"github.com/nbugrovs/oi-version/internal/cli"
)

func main() {
	if err := cli.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
