// Package cli wires up the oi command-line interface.
package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/nikitabugrovsky/oi/internal/mirror"
	"github.com/nikitabugrovsky/oi/internal/store"
)

type app struct {
	mirrorURL string
	source    string
	home      string

	mirror *mirror.Client
	store  *store.Store
}

// Execute runs the oi CLI.
func Execute() error {
	a := &app{}
	root := a.newRootCmd()
	return root.Execute()
}

func (a *app) newRootCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "oi",
		Short:         "Manage installed versions of openshift-install",
		Long:          "oi downloads, installs, and switches between openshift-install versions, similar to how bob manages Neovim versions.",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			return a.init()
		},
	}

	cmd.PersistentFlags().StringVar(&a.mirrorURL, "mirror-url", "", "Base URL of the OpenShift client mirror (overrides --source; use for disconnected/internal mirrors)")
	cmd.PersistentFlags().StringVar(&a.source, "source", "stable", `Release source: "stable" (public mirror.openshift.com) or "ci" (unsupported pre-release/engineering builds from OpenShift's CI release-controller)`)
	cmd.PersistentFlags().StringVar(&a.home, "home", "", "oi data directory (defaults to $OI_HOME or ~/.oi)")

	cmd.AddCommand(
		a.newListRemoteCmd(),
		a.newListCmd(),
		a.newInstallCmd(),
		a.newUseCmd(),
		a.newCurrentCmd(),
		a.newUninstallCmd(),
		a.newWhichCmd(),
		a.newLinkCmd(),
	)

	return cmd
}

func (a *app) init() error {
	home := a.home
	if home == "" {
		h, err := store.DefaultHome()
		if err != nil {
			return err
		}
		home = h
	}
	// Resolve a relative --home/$OI_HOME to an absolute path: symlinks
	// written under <home>/bin record their targets as-is, and a relative
	// target would resolve against the symlink's own directory rather
	// than the working directory the command ran from.
	absHome, err := filepath.Abs(home)
	if err != nil {
		return fmt.Errorf("resolving home directory %q: %w", home, err)
	}
	a.store = store.New(absHome)

	baseURL := a.mirrorURL
	if baseURL == "" {
		switch a.source {
		case "", "stable":
			baseURL = mirror.DefaultBaseURL
		case "ci":
			baseURL = mirror.CIArtifactsBaseURL
		default:
			return fmt.Errorf(`unknown --source %q (expected "stable" or "ci")`, a.source)
		}
	}
	a.mirror = mirror.New(baseURL)
	return nil
}

// usingCISource reports whether the effective mirror is the unsupported
// pre-release CI artifacts host, so commands can surface a warning.
func (a *app) usingCISource() bool {
	return a.mirror != nil && a.mirror.BaseURL == mirror.CIArtifactsBaseURL
}

// warnIfCISource prints a one-line caveat to stderr when pulling from the
// unsupported pre-release CI source, without interfering with stdout
// output that scripts might parse.
func (a *app) warnIfCISource() {
	if a.usingCISource() {
		fmt.Fprintln(os.Stderr, "warning: --source ci serves unsupported pre-release/engineering builds, not official releases")
	}
}
