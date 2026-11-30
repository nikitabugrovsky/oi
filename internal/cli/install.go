package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/nikitabugrovsky/oi/internal/installer"
)

func (a *app) newInstallCmd() *cobra.Command {
	var use bool
	var skipVerify bool

	cmd := &cobra.Command{
		Use:   "install <version>",
		Short: "Download and install an openshift-install version",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			version := args[0]
			ctx := cmd.Context()
			a.warnIfCISource()

			installed, err := a.store.IsInstalled(version)
			if err != nil {
				return err
			}
			if installed {
				fmt.Printf("%s is already installed\n", version)
				if use {
					if err := a.store.Use(version); err != nil {
						return err
					}
					fmt.Printf("now using %s\n", version)
				}
				return nil
			}

			in := installer.New(a.mirror, a.store)

			fmt.Printf("installing openshift-install %s for %s...\n", version, a.store.Target)
			err = in.Install(ctx, version, installer.Options{
				Use:        use,
				SkipVerify: skipVerify,
				Progress:   newProgressPrinter(),
			})
			fmt.Println()
			if err != nil {
				return err
			}

			fmt.Printf("installed %s -> %s\n", version, a.store.BinaryPath(version))
			if use {
				fmt.Printf("now using %s\n", version)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&use, "use", false, "Switch to this version after installing")
	cmd.Flags().BoolVar(&skipVerify, "skip-verify", false, "Skip sha256 checksum verification")
	return cmd
}

// newProgressPrinter returns a progress callback that prints a
// rate-limited, single-line byte counter to stdout so large downloads
// don't flood the terminal (or redirected output) with an update per
// read buffer. Intermediate updates always respect the throttle — even
// once the reported total is reached, since the mirror may under-report
// the size — and the final byte count is printed exactly once when the
// download completes, including when the total was unknown.
func newProgressPrinter() func(downloaded, total int64, done bool) {
	var last time.Time
	show := func(downloaded, total int64) {
		if total > 0 {
			fmt.Printf("\r  %s / %s", humanBytes(downloaded), humanBytes(total))
		} else {
			fmt.Printf("\r  %s", humanBytes(downloaded))
		}
	}
	return func(downloaded, total int64, done bool) {
		now := time.Now()
		if !done && now.Sub(last) < 200*time.Millisecond {
			return
		}
		last = now
		show(downloaded, total)
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for d := n / unit; d >= unit; d /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
