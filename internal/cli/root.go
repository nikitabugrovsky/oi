// Package cli wires up the oi-version command-line interface.
package cli

import (
	"github.com/spf13/cobra"

	"github.com/nbugrovs/oi-version/internal/mirror"
	"github.com/nbugrovs/oi-version/internal/store"
)

type app struct {
	mirrorURL string
	home      string

	mirror *mirror.Client
	store  *store.Store
}

// Execute runs the oi-version CLI.
func Execute() error {
	a := &app{}
	root := a.newRootCmd()
	return root.Execute()
}

func (a *app) newRootCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "oi-version",
		Short:         "Manage installed versions of openshift-install",
		Long:          "oi-version downloads, installs, and switches between openshift-install versions, similar to how bob manages Neovim versions.",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			return a.init()
		},
	}

	cmd.PersistentFlags().StringVar(&a.mirrorURL, "mirror-url", "", "Base URL of the OpenShift client mirror (defaults to the public mirror; override for disconnected/internal mirrors)")
	cmd.PersistentFlags().StringVar(&a.home, "home", "", "oi-version data directory (defaults to $OI_VERSION_HOME or ~/.oi-version)")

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
	a.store = store.New(home)
	a.mirror = mirror.New(a.mirrorURL)
	return nil
}
