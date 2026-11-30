package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/nikitabugrovsky/oi/internal/mirror"
)

func (a *app) newListRemoteCmd() *cobra.Command {
	var limit int

	cmd := &cobra.Command{
		Use:     "list-remote",
		Aliases: []string{"ls-remote"},
		Short:   "List openshift-install versions available on the mirror",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			a.warnIfCISource()

			if _, err := mirror.ArtifactName("0.0.0", a.store.Target); err != nil {
				return err
			}

			var versions []string
			var err error
			if a.usingCISource() {
				// The CI artifacts host's own directory listing is just a
				// pruned cache, not an index of releases: it can miss real
				// accepted builds and retain stale ones. The release-
				// controller's stream pages are the authoritative source.
				versions, err = a.mirror.ListCIReleases(ctx)
			} else {
				versions, err = a.mirror.ListVersions(ctx)
			}
			if err != nil {
				return err
			}
			if limit > 0 && limit < len(versions) {
				versions = versions[:limit]
			}

			installed, err := a.store.Installed()
			if err != nil {
				return err
			}
			installedSet := make(map[string]bool, len(installed))
			for _, v := range installed {
				installedSet[v] = true
			}

			current, err := a.store.Current()
			if err != nil {
				return err
			}

			for _, v := range versions {
				marker := "  "
				switch {
				case v == current:
					marker = "* "
				case installedSet[v]:
					marker = "+ "
				}
				fmt.Printf("%s%s\n", marker, v)
			}
			return nil
		},
	}

	cmd.Flags().IntVar(&limit, "limit", 30, "Maximum number of versions to show, newest first (0 = no limit)")
	return cmd
}
