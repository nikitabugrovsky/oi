package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

func (a *app) newLinkCmd() *cobra.Command {
	var force bool

	cmd := &cobra.Command{
		Use:   "link [path]",
		Short: "Point a PATH location at the oi-version-managed binary",
		Long: "Point a PATH location (default: ~/.local/bin/openshift-install) at the " +
			"oi-version-managed symlink, so a shell that already has that directory on " +
			"PATH picks up whichever version is active without also needing " +
			"~/.oi-version/bin on PATH.\n\n" +
			"Run this once; switching versions with 'oi-version use' keeps working " +
			"through it automatically. If something other than an oi-version symlink " +
			"already exists at the target path, pass --force to replace it (the " +
			"existing file is backed up, not deleted).",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("determining home directory: %w", err)
			}
			path := filepath.Join(home, ".local", "bin", "openshift-install")
			if len(args) == 1 {
				path = expandHome(home, args[0])
			}

			backup, err := a.store.LinkExternal(path, force)
			if err != nil {
				return err
			}

			fmt.Printf("%s -> %s\n", path, a.store.ActiveLink())
			if backup != "" {
				fmt.Printf("backed up previous file to %s\n", backup)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&force, "force", false, "Replace an existing file or symlink at the target path (backs it up first)")
	return cmd
}

// expandHome expands a leading "~" or "~/" in path using home. It leaves
// other paths (including "~otheruser/...") untouched.
func expandHome(home, path string) string {
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}
