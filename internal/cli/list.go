package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func (a *app) newListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List installed openshift-install versions",
		RunE: func(cmd *cobra.Command, args []string) error {
			versions, err := a.store.Installed()
			if err != nil {
				return err
			}
			if len(versions) == 0 {
				fmt.Printf("no versions installed for %s (run: oi-version install <version>)\n", a.store.Target)
				return nil
			}

			current, err := a.store.Current()
			if err != nil {
				return err
			}

			for _, v := range versions {
				if v == current {
					fmt.Printf("* %s\n", v)
				} else {
					fmt.Printf("  %s\n", v)
				}
			}
			return nil
		},
	}
}
