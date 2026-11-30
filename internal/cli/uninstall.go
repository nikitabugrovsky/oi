package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func (a *app) newUninstallCmd() *cobra.Command {
	var force bool

	cmd := &cobra.Command{
		Use:     "uninstall <version>",
		Aliases: []string{"remove", "rm"},
		Short:   "Remove an installed openshift-install version",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			version := args[0]
			if err := a.store.Remove(version, force); err != nil {
				return err
			}
			fmt.Printf("removed %s\n", version)
			return nil
		},
	}

	cmd.Flags().BoolVar(&force, "force", false, "Remove even if it is the active version")
	return cmd
}
