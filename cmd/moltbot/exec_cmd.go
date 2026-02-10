package main

import (
	"context"
	"time"

	"github.com/spf13/cobra"

	"moltbot/internal/dockercli"
)

// exec runs OpenClaw CLI commands inside the running gateway container.
func newExecCmd(a *app) *cobra.Command {
	var noTTY bool
	var name string

	cmd := &cobra.Command{
		Use:   "exec [args...]",
		Short: "Execute OpenClaw CLI commands inside the gateway container",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if name == "" {
				name = a.cfg.Docker.Container
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Minute)
			defer cancel()

			// Run: node dist/index.js <args...>
			execArgs := append([]string{"node", "dist/index.js"}, args...)
			return a.docker.Exec(ctx, dockercli.ExecOptions{
				Container: name,
				TTY:       !noTTY,
				Stdin:     true,
				Args:      execArgs,
			})
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "gateway container name (default from config docker.container)")
	cmd.Flags().BoolVar(&noTTY, "no-tty", false, "disable TTY")
	return cmd
}
