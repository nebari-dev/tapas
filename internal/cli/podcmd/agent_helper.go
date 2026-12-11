package podcmd

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/nebari-dev/javo/internal/agenthelper"
)

// NewAgentHelper is the credential helper sidecar of a coding-agent app
// (internal/agenthelper): it holds the app's API token and model key and adds
// them to the agent's calls. A job run's helper is started with --run, the
// run's row id, and names the run and its pod on MCP calls. With --check it
// only reports whether a helper answers on --socket (the sidecar's startup
// probe).
func NewAgentHelper() *cobra.Command {
	var sock, listen, run string
	var check bool
	cmd := &cobra.Command{
		Use:   "agent-helper",
		Short: "Serve a coding-agent app's API and model calls with its credentials (the agent app's sidecar)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if check {
				return agenthelper.Ready(sock)
			}
			cfg, err := helperConfig(os.Getenv, run)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return agenthelper.Run(ctx, cfg, sock, listen)
		},
	}
	cmd.Flags().StringVar(&sock, "socket", "", "unix socket to serve on")
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:7690", "local TCP address to serve on")
	cmd.Flags().StringVar(&run, "run", "", "the job run's row id, sent on MCP calls with the pod's name from $"+agenthelper.PodNameEnv+" (none for an app)")
	cmd.Flags().BoolVar(&check, "check", false, "only check that a helper answers on --socket")
	_ = cmd.MarkFlagRequired("socket")
	return cmd
}

// helperConfig is the helper's configuration from its environment, with the
// run from --run and the attempt from the pod's name. A run needs the pod's
// name: without it the gateway would refuse every call of the run.
func helperConfig(getenv func(string) string, run string) (agenthelper.Config, error) {
	cfg, err := agenthelper.ConfigFromEnv(getenv)
	if err != nil {
		return agenthelper.Config{}, err
	}
	cfg.Run, cfg.Attempt = run, getenv(agenthelper.PodNameEnv)
	if cfg.Run != "" && cfg.Attempt == "" {
		return agenthelper.Config{}, fmt.Errorf("--run needs the pod's name in %s", agenthelper.PodNameEnv)
	}
	return cfg, nil
}
