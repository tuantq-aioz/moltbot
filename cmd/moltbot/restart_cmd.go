package main

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"moltbot/internal/dockercli"
)

func newRestartCmd(a *app) *cobra.Command {
	var useCompose bool
	var project string

	cmd := &cobra.Command{
		Use:   "restart",
		Short: "Restart containers (compose restart or docker restart)",
		RunE: func(cmd *cobra.Command, args []string) error {
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			composeFile := filepath.Join(wd, ".moltbot", "docker-compose.yml")
			envFile := filepath.Join(wd, ".moltbot", "compose.env")

			if project == "" {
				project = a.cfg.Compose.Project
			}
			if !useCompose {
				// Auto-detect compose if file exists.
				if _, err := os.Stat(composeFile); err == nil {
					useCompose = true
				}
			}

			ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
			defer cancel()

			if useCompose {
				return a.docker.ComposeRestart(ctx, dockercli.ComposeRestartOptions{
					WorkDir: wd,
					Files:   []string{composeFile},
					EnvFile: envFile,
					Project: project,
				})
			}

			return a.docker.Restart(ctx, a.cfg.Docker.Container)
		},
	}

	cmd.Flags().BoolVar(&useCompose, "compose", false, "use docker compose restart (auto-detected if .moltbot exists)")
	cmd.Flags().StringVar(&project, "project", "", "docker compose project name (default from config compose.project)")
	return cmd
}
