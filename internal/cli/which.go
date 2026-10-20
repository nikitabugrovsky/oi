package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func (a *app) newWhichCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "which",
		Short: "Print the path to the active openshift-install binary",
		RunE: func(cmd *cobra.Command, args []string) error {
			current, err := a.store.Current()
			if err != nil {
				return err
			}
			if current == "" {
				return fmt.Errorf("no version is active (run: oi-version use <version>)")
			}
			fmt.Println(a.store.BinaryPath(current))
			return nil
		},
	}
}
