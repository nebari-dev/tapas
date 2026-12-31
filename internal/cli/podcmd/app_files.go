package podcmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/nebari-dev/javo/internal/appfiles"
	"github.com/nebari-dev/javo/internal/cli/exitcode"
)

// NewAppFiles is the step that gives an app made in a Slack channel a copy of
// its own folder (internal/appfiles). It hands what it copied to the
// controller as its termination message; a failure prints its reason to
// stderr, as source-check's does. With --store alone it makes the folder the
// copies are kept in.
func NewAppFiles() *cobra.Command {
	var s appfiles.Spec
	var store bool
	var termLog string
	cmd := &cobra.Command{
		Use:           "app-files",
		Short:         "Copy the folder of an app made in a Slack channel",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if store {
				return appfiles.MakeStore(s.Volume, s.Live)
			}
			f, err := appfiles.Give(s)
			if err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.Error{Code: 1}
			}
			if err := os.WriteFile(termLog, []byte(appfiles.Say(f)), 0o644); err != nil {
				return fmt.Errorf("write the termination message: %w", err)
			}
			return nil
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&store, "store", false, "only make the folder the copies are kept in")
	fl.StringVar(&s.Volume, "volume", "", "where the channel's volume is")
	fl.StringVar(&s.Home, "home", "", "the app's own home, to copy to")
	fl.StringVar(&s.Scratch, "scratch", "", "an empty folder of the pod's own, for the app's environments")
	fl.BoolVar(&s.Pixi, "pixi", false, "the app runs where pixi is: leave out environments that have a lock file")
	fl.StringVar(&s.App, "app", "", "id of the app")
	fl.StringVar(&s.File, "file", "", "what the app opens, from the top of the volume")
	fl.StringVar(&s.Copy, "copy", "", "the saved copy to start from; none takes the folder as it is")
	fl.StringArrayVar(&s.Never, "never", nil, "a folder that is no app's own (repeatable)")
	fl.StringArrayVar(&s.Others, "other", nil, "what another app of the channel opens (repeatable)")
	fl.StringArrayVar(&s.Live, "live", nil, "id of an app of the channel (repeatable)")
	fl.StringVar(&termLog, "termination-log", "/dev/termination-log", "file Kubernetes reads as the termination message")
	_ = cmd.MarkFlagRequired("volume")
	return cmd
}
