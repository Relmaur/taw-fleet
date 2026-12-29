package cli

import (
	"errors"

	"github.com/spf13/cobra"
)

func newPurgeCmd(d Deps, g *globals) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "purge <site>",
		Short: "Clear a production site's page caches",
		Long: "Asks the live site's companion (0.5.1+, signed) to clear the whole site's page caches:\n" +
			"Hummingbird, WP Rocket, LiteSpeed, W3 Total Cache, WP Super Cache, WP Fastest Cache,\n" +
			"SiteGround's and WPMU DEV hosting's. Then it checks that the home page no longer comes\n" +
			"from a cache. Asks first. Wait until a deploy has finished: a cache cleared while it runs\n" +
			"is rebuilt from the old code. A rollout does this by itself.",
		Example: "  taw-fleet purge ls-mxico",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if g.offline {
				return errors.New("this needs the live site: run it without --offline")
			}
			s, a, err := resolveSite(cmd, d, g, args[0])
			if err != nil {
				return err
			}
			task, err := a.PurgeTask(*s)
			if err != nil {
				return err
			}
			sum, err := runTask(cmd, d, task, yes, task.Ask)
			if errors.Is(err, errCancelled) {
				return nil
			}
			if err != nil {
				return err
			}
			return printSummary(cmd, d, sum)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask")
	return cmd
}
