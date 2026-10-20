package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func (a *app) newUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "use <version>",
		Short: "Switch the active openshift-install version",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			version := args[0]
			if err := a.store.Use(version); err != nil {
				return err
			}
			fmt.Printf("now using %s\n", version)
			return nil
		},
	}
}
