package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"moltbot/internal/config"
	"moltbot/internal/dockercli"
)

type app struct {
	cfgPath  string
	cfg      config.Config
	docker   *dockercli.Client
	logLevel string
}

func newRootCmd() *cobra.Command {
	a := &app{
		docker: dockercli.New(),
	}

	cmd := &cobra.Command{
		Use:   "moltbot",
		Short: "Manage a local OpenClaw (boltbot) docker install",
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// Resolve default config path if not provided.
			if a.cfgPath == "" {
				p, err := config.DefaultPath()
				if err != nil {
					return err
				}
				a.cfgPath = p
			}

			c, err := config.LoadOrDefault(a.cfgPath)
			if err != nil {
				return err
			}
			a.cfg = c

			// Set docker debug logging based on --log-level.
			switch a.logLevel {
			case "", "info", "warn", "error":
				a.docker.Debug = false
			case "debug":
				a.docker.Debug = true
			default:
				return fmt.Errorf("invalid --log-level %q (use debug|info|warn|error)", a.logLevel)
			}
			return nil
		},
		SilenceUsage:  true,
		SilenceErrors: false,
	}

	cmd.PersistentFlags().StringVar(&a.cfgPath, "config", "", "config file path (default: ~/.config/moltbot/config.json)")
	cmd.PersistentFlags().StringVar(&a.logLevel, "log-level", "info", "log level (debug|info|warn|error)")

	cmd.AddCommand(
		newConfigCmd(a),
		newCloneCmd(a),
		newBuildCmd(a),
		newRunCmd(a),
		newExecCmd(a),
		newRestartCmd(a),
		newStopCmd(a),
		newStatusCmd(a),
		newLogsCmd(a),
		newURLsCmd(a),
		newCleanupCmd(a),
		newServeCmd(a),
	)

	cmd.SetOut(os.Stdout)
	cmd.SetErr(os.Stderr)

	cmd.Long = fmt.Sprintf(`moltbot manages OpenClaw (boltbot) docker resources.

HTTP:
  GET  /api/health
  GET  /api/config
  GET  /api/docker/status
  POST /api/docker/build
  POST /api/docker/run
  POST /api/docker/stop
  WS   /ws/logs
`)

	return cmd
}
