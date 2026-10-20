package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func (a *app) newCurrentCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "current",
		Short: "Show the active openshift-install version",
		RunE: func(cmd *cobra.Command, args []string) error {
			current, err := a.store.Current()
			if err != nil {
				return err
			}
			if current == "" {
				fmt.Println("no version is active (run: oi-version use <version>)")
				return nil
			}
			fmt.Printf("%s (%s)\n", current, a.store.ActiveLink())
			return nil
		},
	}
}
