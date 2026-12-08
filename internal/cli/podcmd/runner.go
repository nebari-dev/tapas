// Package podcmd holds the commands the platform's own pods run: the job
// runner, init container steps and the NetworkPolicy probe.
package podcmd

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/nebari-dev/javo/internal/cli/exitcode"
	"github.com/nebari-dev/javo/internal/jobs/agentrun"
	"github.com/nebari-dev/javo/internal/jobs/engine"
	"github.com/nebari-dev/javo/internal/jobs/runner"
	"github.com/nebari-dev/javo/internal/pixienv"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/workload"
)

// NewRunner is the entrypoint of a job pod's main container: it runs the
// spec in env JAVO_RUN. "runner install" copies this binary for the init container.
func NewRunner(engines *engine.Registry) *cobra.Command {
	var home, termLog string
	cmd := &cobra.Command{
		Use:           "runner",
		Short:         "Run one job run from the spec in JAVO_RUN",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var s runner.Spec
			raw := os.Getenv("JAVO_RUN")
			if raw == "" {
				return specFailed(termLog, "JAVO_RUN is not set")
			}
			if err := json.Unmarshal([]byte(raw), &s); err != nil {
				return specFailed(termLog, "JAVO_RUN is not valid JSON: "+err.Error())
			}
			runID := os.Getenv("JAVO_RUN_ID")
			if runID == "" {
				return specFailed(termLog, "JAVO_RUN_ID is not set")
			}
			// A timeout, stop or drain sends SIGTERM to PID 1; cancelling kills the
			// engine so Run can still write result.json and the termination message.
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGTERM, os.Interrupt)
			defer stop()
			code := runner.Run(ctx, runner.Config{
				Home: home, RunID: runID, TerminationLog: termLog,
				Registry: engines, Exec: runner.WithPodUser(runner.PodUser(os.Getenv), runner.DefaultExec),
			}, s)
			if code != runner.ExitOK {
				return exitcode.Error{Code: code}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&home, "home", podspec.HomeDir, "the user's home directory")
	// Kubernetes reads the message from a fixed file; an executor with no
	// such file names one of the run's own in the variable.
	cmd.Flags().StringVar(&termLog, "termination-log", cmp.Or(os.Getenv(workload.EnvTerminationLog), "/dev/termination-log"),
		"file the executor reads as the termination message (default: $"+workload.EnvTerminationLog+", else the one Kubernetes reads)")

	var to, pixiConfig string
	install := &cobra.Command{
		Use:   "install",
		Short: "Copy this binary to --to (the init container step; the image has no cp)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			self, err := os.Executable()
			if err != nil {
				return err
			}
			if err := installBinary(self, to); err != nil {
				return err
			}
			if pixiConfig == "" {
				return nil
			}
			return writePixiConfig(os.Getenv(pixienv.PixiConfigEnv), pixiConfig)
		},
	}
	install.Flags().StringVar(&to, "to", "", "destination path")
	install.Flags().StringVar(&pixiConfig, "pixi-config", "", "folder to write pixi's config.toml to, from $"+pixienv.PixiConfigEnv+" (base64); none when it is unset")
	_ = install.MarkFlagRequired("to")
	cmd.AddCommand(install, newAgentRun())
	return cmd
}

// newAgentRun is the step of a job of engine agent (internal/jobs/engines/agent):
// one headless pi run with the prompt after --.
func newAgentRun() *cobra.Command {
	var c agentrun.Config
	cmd := &cobra.Command{
		Use:           "agent-run --run-dir DIR --home DIR [--folder F] [--skill S]... -- PROMPT",
		Short:         "Run pi once, headless, for a job's run (the agent engine's step)",
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			c.Prompt, c.Env, c.Log = args[0], os.Environ(), cmd.ErrOrStderr()
			if code := agentrun.Run(cmd.Context(), c); code != agentrun.ExitOK {
				return exitcode.Error{Code: code}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&c.RunDir, "run-dir", "", "the run folder, for the transcript and the summary")
	cmd.Flags().StringVar(&c.Home, "home", podspec.HomeDir, "the user's home directory")
	cmd.Flags().StringVar(&c.Folder, "folder", "", "where pi works, relative to the home directory")
	cmd.Flags().StringArrayVar(&c.Skills, "skill", nil, "a skill pi loads, relative to the home directory (repeatable)")
	_ = cmd.MarkFlagRequired("run-dir")
	return cmd
}

// specFailed records a termination message for a spec the runner cannot read,
// so the failure carries a catalog reason and a code podFailurePolicy maps.
func specFailed(termLog, message string) error {
	return exitcode.Error{Code: runner.Fail(termLog, reasons.TemplateInvalid, message)}
}

// writePixiConfig writes encoded, decoded, to dir/config.toml, readable by
// every user of the pod; nothing when encoded is empty.
func writePixiConfig(encoded, dir string) error {
	if encoded == "" {
		return nil
	}
	conf, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return fmt.Errorf("pixi config in %s: %w", pixienv.PixiConfigEnv, err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("pixi config: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), conf, 0o644); err != nil {
		return fmt.Errorf("pixi config: %w", err)
	}
	return nil
}

func installBinary(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return runner.CopyFile(src, dst, 0o755)
}
