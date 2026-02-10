package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"moltbot/internal/dockercli"
)

func newCleanupCmd(a *app) *cobra.Command {
	var (
		dryRun      bool
		removeRepo  bool
		removeDB    bool
		removeCfg   bool
		removeImage bool
	)

	cmd := &cobra.Command{
		Use:   "cleanup [instance-id]",
		Short: "Stop containers and remove local generated artifacts",
		Long: strings.TrimSpace(`
cleanup will:
- With instance-id: stop that instance (compose down) and remove ~/.config/moltbot/instances/<instance-id>/ entirely. No config file needed.
- Without instance-id: stop containers (compose down if .moltbot/docker-compose.yml exists in cwd, else docker stop/rm), delete .moltbot/ and ~/.config/moltbot/runtime.

Optional flags (only when run without instance-id): --repo, --db, --rm-config, --image.
`),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
			defer cancel()

			baseCfg, err := os.UserConfigDir()
			if err != nil {
				return err
			}

			// Cleanup by instance id: no config needed; paths derived from id.
			if len(args) >= 1 {
				instID := strings.TrimSpace(args[0])
				if instID == "" {
					return fmt.Errorf("instance-id cannot be empty")
				}
				if strings.ContainsAny(instID, `/\\.`) {
					return fmt.Errorf("invalid instance-id %q", instID)
				}
				instDir := filepath.Join(baseCfg, "moltbot", "instances", instID)
				composeFile := filepath.Join(instDir, ".moltbot", "docker-compose.yml")
				envFile := filepath.Join(instDir, ".moltbot", "compose.env")
				project := "moltbot-" + instID

				if fileExists(composeFile) {
					_ = maybe(cmd, dryRun, "docker compose down (project "+project+")", func() error {
						return a.docker.ComposeDown(ctx, dockercli.ComposeDownOptions{
							WorkDir: instDir,
							Files:   []string{composeFile},
							EnvFile: envFile,
							Project: project,
							Volumes: false,
						})
					})
				}
				if fileExists(instDir) {
					if err := maybe(cmd, dryRun, "remove "+instDir, func() error { return os.RemoveAll(instDir) }); err != nil {
						return err
					}
				}
				fmt.Fprintln(cmd.OutOrStdout(), "cleanup done (instance "+instID+")")
				return nil
			}

			// Original behavior: cwd-based + config.
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			runtimeDir := filepath.Join(baseCfg, "moltbot", "runtime")
			composeDir := filepath.Join(wd, ".moltbot")
			composeFile := filepath.Join(composeDir, "docker-compose.yml")
			envFile := filepath.Join(composeDir, "compose.env")

			// 1) Stop containers (best-effort, continue on error).
			if fileExists(composeFile) {
				_ = maybe(cmd, dryRun, "docker compose down", func() error {
					return a.docker.ComposeDown(ctx, dockercli.ComposeDownOptions{
						WorkDir: wd,
						Files:   []string{composeFile},
						EnvFile: envFile,
						Project: a.cfg.Compose.Project,
						Volumes: false,
					})
				})
			} else {
				_ = maybe(cmd, dryRun, "docker stop/rm "+a.cfg.Docker.Container, func() error {
					_ = a.docker.Stop(ctx, a.cfg.Docker.Container)
					_ = a.docker.Remove(ctx, a.cfg.Docker.Container)
					return nil
				})
			}

			// 2) Remove local artifacts.
			if fileExists(composeDir) {
				if err := maybe(cmd, dryRun, "remove "+composeDir, func() error { return os.RemoveAll(composeDir) }); err != nil {
					return err
				}
			}
			if fileExists(runtimeDir) {
				if err := maybe(cmd, dryRun, "remove "+runtimeDir, func() error { return os.RemoveAll(runtimeDir) }); err != nil {
					return err
				}
			}

			if removeDB {
				if strings.EqualFold(strings.TrimSpace(a.cfg.Database.Driver), "sqlite") ||
					strings.EqualFold(strings.TrimSpace(a.cfg.Database.Driver), "sqlite3") {
					dsn := strings.TrimSpace(a.cfg.Database.DSN)
					if dsn != "" && !strings.HasPrefix(dsn, "file:") {
						if fileExists(dsn) {
							if err := maybe(cmd, dryRun, "remove "+dsn, func() error { return os.Remove(dsn) }); err != nil {
								return err
							}
						}
					}
				}
			}

			if removeRepo {
				repoAbs, err := filepath.Abs(a.cfg.Repo.Dir)
				if err != nil {
					return err
				}
				if fileExists(repoAbs) {
					if err := maybe(cmd, dryRun, "remove "+repoAbs, func() error { return os.RemoveAll(repoAbs) }); err != nil {
						return err
					}
				}
			}

			if removeCfg {
				if fileExists(a.cfgPath) {
					if err := maybe(cmd, dryRun, "remove "+a.cfgPath, func() error { return os.Remove(a.cfgPath) }); err != nil {
						return err
					}
				}
			}

			if removeImage {
				_ = maybe(cmd, dryRun, "docker image rm "+a.cfg.Docker.Image, func() error {
					return runDockerImageRemove(ctx, a.docker, a.cfg.Docker.Image)
				})
			}

			fmt.Fprintln(cmd.OutOrStdout(), "cleanup done")
			return nil
		},
	}

	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print actions without performing them")
	cmd.Flags().BoolVar(&removeRepo, "repo", false, "also delete the cloned repo dir (repo.dir)")
	cmd.Flags().BoolVar(&removeDB, "db", false, "also delete sqlite db file (database.dsn)")
	cmd.Flags().BoolVar(&removeCfg, "rm-config", false, "also delete the config file at --config path")
	cmd.Flags().BoolVar(&removeImage, "image", false, "also remove the docker image tag (best-effort)")

	return cmd
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func maybe(cmd *cobra.Command, dry bool, label string, fn func() error) error {
	if dry {
		fmt.Fprintln(cmd.OutOrStdout(), "[dry-run]", label)
		return nil
	}
	fmt.Fprintln(cmd.OutOrStdout(), label)
	return fn()
}

func runDockerImageRemove(ctx context.Context, d *dockercli.Client, tag string) error {
	// Minimal: shell out via docker binary using same client; keep logic here to avoid
	// expanding dockercli surface too much.
	// We reuse Client.Bin but not its other methods.
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return nil
	}
	// We intentionally ignore output; caller treats errors as non-fatal.
	// Use exec.CommandContext directly to avoid changing dockercli API further.
	// (This is still inside our process, not a tool call.)
	cmd := exec.CommandContext(ctx, d.Bin, "image", "rm", "-f", tag)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
