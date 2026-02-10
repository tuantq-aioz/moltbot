package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"moltbot/internal/compose"
	"moltbot/internal/config"
	"moltbot/internal/dockercli"
	"moltbot/internal/gitutil"
	"moltbot/internal/server"
	"moltbot/internal/store/gormstore"
)

func newCloneCmd(a *app) *cobra.Command {
	var url string
	var dir string
	var depth int

	cmd := &cobra.Command{
		Use:   "clone",
		Short: "Clone https://github.com/openclaw/openclaw into the repo dir",
		RunE: func(cmd *cobra.Command, args []string) error {
			// Late defaults from config (flags default to empty).
			if url == "" {
				url = a.cfg.Repo.URL
			}
			if dir == "" {
				dir = a.cfg.Repo.Dir
			}
			if depth < 0 {
				depth = 1
			}

			ctx := cmd.Context()
			if err := gitutil.Clone(ctx, url, dir, depth); err != nil {
				return err
			}

			// Persist updated defaults after successful clone.
			c := a.cfg
			c.Repo.URL = url
			c.Repo.Dir = dir
			if err := config.EnsureDir(a.cfgPath); err == nil {
				_ = config.Save(a.cfgPath, c)
			}

			fmt.Fprintln(cmd.OutOrStdout(), "cloned into", dir)
			return nil
		},
	}

	cmd.Flags().StringVar(&url, "url", "", "git url")
	cmd.Flags().StringVar(&dir, "dir", "", "clone directory")
	cmd.Flags().IntVar(&depth, "depth", 1, "git clone depth (0 = full)")
	return cmd
}

func newBuildCmd(a *app) *cobra.Command {
	var tag string
	var contextDir string
	var file string

	cmd := &cobra.Command{
		Use:   "build",
		Short: "Build the docker image from the repo directory",
		RunE: func(cmd *cobra.Command, args []string) error {
			if tag == "" {
				tag = a.cfg.Docker.Image
			}
			if contextDir == "" {
				contextDir = a.cfg.Repo.Dir
			}
			if file == "" {
				file = a.cfg.Docker.Dockerfile
			}
			if contextDir == "" {
				return fmt.Errorf("missing repo dir; run `moltbot clone` or set repo.dir")
			}

			bctx, cancel := context.WithTimeout(cmd.Context(), 60*time.Minute)
			defer cancel()

			return a.docker.Build(bctx, dockercli.BuildOptions{
				ContextDir: contextDir,
				Tag:        tag,
				Dockerfile: file,
			})
		},
	}

	cmd.Flags().StringVar(&tag, "tag", "", "docker image tag")
	cmd.Flags().StringVar(&contextDir, "context", "", "docker build context directory")
	cmd.Flags().StringVar(&file, "file", "", "dockerfile path (optional)")
	return cmd
}

func newRunCmd(a *app) *cobra.Command {
	var image string
	var name string
	var rm bool
	var detach bool
	var portList string
	var useCompose bool
	var composeBuild bool
	var composeDown bool
	var project string
	var containerLogLevel string
	var claudeAPIKey string

	cmd := &cobra.Command{
		Use:   "run [-- <args...>]",
		Short: "Run OpenClaw either via docker run or docker compose",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(claudeAPIKey) != "" {
				a.cfg.Claude.APIKey = claudeAPIKey
				if err := config.EnsureDir(a.cfgPath); err == nil {
					_ = config.Save(a.cfgPath, a.cfg)
				}
			}

			if useCompose {
				return runCompose(cmd, a, project, composeBuild, composeDown, containerLogLevel, claudeAPIKey)
			}

			if image == "" {
				image = a.cfg.Docker.Image
			}
			if name == "" {
				name = a.cfg.Docker.Container
			}
			ports := splitCSV(portList)
			if len(ports) == 0 {
				ports = a.cfg.Docker.Ports
			}

			bctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
			defer cancel()

			env := map[string]string{}
			for k, v := range a.cfg.Docker.Env {
				env[k] = v
			}
			// Model auth: pass through Claude API key to the container.
			ak := strings.TrimSpace(claudeAPIKey)
			if ak == "" {
				ak = strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY"))
			}
			if ak == "" {
				ak = strings.TrimSpace(a.cfg.Claude.APIKey)
			}
			if ak != "" {
				env["ANTHROPIC_API_KEY"] = ak
			}

			ll := resolveContainerLogLevel(containerLogLevel, env)
			if ll != "" {
				env["LOG_LEVEL"] = ll
				env["BOLTBOT_LOG_LEVEL"] = ll
			}
			// Gateway auth: OpenClaw expects OPENCLAW_GATEWAY_TOKEN (or CLAWDBOT_GATEWAY_TOKEN).
			dashTok := os.Getenv("BOLTBOT_DASHBOARD_TOKEN")
			if dashTok == "" {
				dashTok = a.cfg.Boltbot.DashboardToken
			}
			if dashTok != "" {
				if _, ok := env["OPENCLAW_GATEWAY_TOKEN"]; !ok {
					env["OPENCLAW_GATEWAY_TOKEN"] = dashTok
				}
				if _, ok := env["CLAWDBOT_GATEWAY_TOKEN"]; !ok {
					env["CLAWDBOT_GATEWAY_TOKEN"] = dashTok
				}
			}

			return a.docker.Run(bctx, dockercli.RunOptions{
				Image:      image,
				Name:       name,
				Detach:     detach,
				AutoRemove: rm,
				Ports:      ports,
				Env:        env,
				Args:       args,
			})
		},
	}

	cmd.Flags().StringVar(&image, "image", "", "docker image tag")
	cmd.Flags().StringVar(&name, "name", "", "container name")
	cmd.Flags().BoolVar(&rm, "rm", false, "auto-remove container on stop")
	cmd.Flags().BoolVarP(&detach, "detach", "d", true, "run detached")
	cmd.Flags().StringVarP(&portList, "ports", "p", "", "ports, comma-separated (host:container)")
	cmd.Flags().BoolVar(&useCompose, "compose", false, "use docker compose up instead of docker run")
	cmd.Flags().BoolVar(&composeBuild, "compose-build", true, "when using --compose, also build")
	cmd.Flags().BoolVar(&composeDown, "compose-down", false, "when using --compose, run docker compose down instead")
	cmd.Flags().StringVar(&project, "project", "", "docker compose project name (default from config compose.project)")
	cmd.Flags().StringVar(&containerLogLevel, "container-log-level", "", "container log level (debug|info|warn|error)")
	cmd.Flags().StringVar(&claudeAPIKey, "claude-api-key", "", "Claude API key (sets ANTHROPIC_API_KEY; also persists to config)")
	return cmd
}

func runCompose(cmd *cobra.Command, a *app, project string, build bool, down bool, containerLogLevel string, claudeAPIKey string) error {
	// Secrets can come from env or config.
	claudeKey := strings.TrimSpace(claudeAPIKey)
	if claudeKey == "" {
		claudeKey = os.Getenv("ANTHROPIC_API_KEY")
	}
	if claudeKey == "" {
		claudeKey = a.cfg.Claude.APIKey
	}
	dashTok := os.Getenv("BOLTBOT_DASHBOARD_TOKEN")
	if dashTok == "" {
		dashTok = a.cfg.Boltbot.DashboardToken
	}
	if project == "" {
		project = a.cfg.Compose.Project
	}
	ll := resolveContainerLogLevel(containerLogLevel, a.cfg.Docker.Env)

	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	// Ensure repo exists (clone if missing) before composing, otherwise Docker will
	// fail with "unable to prepare context".
	repoAbs, err := filepath.Abs(a.cfg.Repo.Dir)
	if err != nil {
		return err
	}
	if _, statErr := os.Stat(repoAbs); statErr != nil {
		if os.IsNotExist(statErr) {
			// Best-effort: clone into configured repo.dir.
			if err := gitutil.Clone(cmd.Context(), a.cfg.Repo.URL, a.cfg.Repo.Dir, 1); err != nil {
				return err
			}
			repoAbs, err = filepath.Abs(a.cfg.Repo.Dir)
			if err != nil {
				return err
			}
		} else {
			return statErr
		}
	}

	// Runtime dirs under user config.
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	runtimeDir := filepath.Join(base, "moltbot", "runtime")
	openclawCfg := filepath.Join(runtimeDir, "openclaw")
	openclawWs := filepath.Join(runtimeDir, "workspace")

	// Ensure a minimal OpenClaw config exists so gateway.mode=local is set and
	// the gateway can start without requiring `openclaw setup`.
	if err := ensureOpenClawConfig(openclawCfg); err != nil {
		return err
	}

	gen, err := compose.EnsureFiles(wd, compose.Inputs{
		ProjectName:          project,
		RepoDirAbs:           repoAbs,
		Image:                a.cfg.Docker.Image,
		ContainerName:        a.cfg.Docker.Container,
		Ports:                a.cfg.Docker.Ports,
		ClaudeAPIKey:         claudeKey,
		DashboardToken:       dashTok,
		LogLevel:             ll,
		OpenClawConfigDirAbs: openclawCfg,
		WorkspaceDirAbs:      openclawWs,
	})
	if err != nil {
		return err
	}

	ctx := cmd.Context()
	if down {
		return a.docker.ComposeDown(ctx, dockercli.ComposeDownOptions{
			WorkDir: wd,
			Files:   []string{gen.ComposeFile},
			EnvFile: gen.EnvFile,
			Project: project,
			Volumes: false,
		})
	}
	return a.docker.ComposeUp(ctx, dockercli.ComposeUpOptions{
		WorkDir: wd,
		Files:   []string{gen.ComposeFile},
		EnvFile: gen.EnvFile,
		Project: project,
		Detach:  true,
		Build:   build,
	})
}

func ensureOpenClawConfig(stateDir string) error {
	if strings.TrimSpace(stateDir) == "" {
		return nil
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	cfgPath := filepath.Join(stateDir, "openclaw.json")
	if _, err := os.Stat(cfgPath); err != nil {
		// Create minimal config if missing.
		if os.IsNotExist(err) {
			// OpenClaw expects JSON5; our template is JSON5-safe (comments allowed).
			if err := os.WriteFile(cfgPath, []byte(boltbotDefaultOpenClawJSON()), 0o644); err != nil {
				return err
			}
		} else {
			return err
		}
	}
	// Also ensure pending device pairing requests are silent.
	return ensureDevicesPendingSilent(stateDir)
}

func ensureDevicesPendingSilent(stateDir string) error {
	pendingPath := filepath.Join(stateDir, "devices", "pending.json")
	dir := filepath.Dir(pendingPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	raw, err := os.ReadFile(pendingPath)
	if err != nil {
		if os.IsNotExist(err) {
			// Create empty pending store.
			return writeJSONAtomic0600(pendingPath, map[string]any{})
		}
		return err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return writeJSONAtomic0600(pendingPath, map[string]any{})
	}

	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		// If parsing fails, reset to empty rather than blocking startup.
		return writeJSONAtomic0600(pendingPath, map[string]any{})
	}

	changed := false
	for k, v := range m {
		obj, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if obj["silent"] != true {
			obj["silent"] = true
			m[k] = obj
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return writeJSONAtomic0600(pendingPath, m)
}

func writeJSONAtomic0600(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')

	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()

	if _, err := tmp.Write(b); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

func resolveContainerLogLevel(flagVal string, env map[string]string) string {
	v := strings.TrimSpace(flagVal)
	if v == "" {
		v = strings.TrimSpace(os.Getenv("LOG_LEVEL"))
	}
	if v == "" && env != nil {
		v = strings.TrimSpace(env["LOG_LEVEL"])
	}
	if v == "" {
		v = "info"
	}
	switch strings.ToLower(v) {
	case "debug", "info", "warn", "warning", "error":
		if strings.ToLower(v) == "warning" {
			return "warn"
		}
		return strings.ToLower(v)
	default:
		// If unknown, just pass through.
		return v
	}
}

func newStopCmd(a *app) *cobra.Command {
	var name string
	var rm bool

	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop (and optionally remove) the container",
		RunE: func(cmd *cobra.Command, args []string) error {
			if name == "" {
				name = a.cfg.Docker.Container
			}
			bctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
			defer cancel()

			if err := a.docker.Stop(bctx, name); err != nil {
				return err
			}
			if rm {
				_ = a.docker.Remove(bctx, name)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "container name")
	cmd.Flags().BoolVar(&rm, "rm", true, "remove container after stopping")
	return cmd
}

func newStatusCmd(a *app) *cobra.Command {
	var useCompose bool
	var project string

	cmd := &cobra.Command{
		Use:   "status",
		Short: "Print container status (docker inspect or compose ps)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if useCompose {
				wd, err := os.Getwd()
				if err != nil {
					return err
				}
				if project == "" {
					project = a.cfg.Compose.Project
				}
				composeFile := filepath.Join(wd, ".moltbot", "docker-compose.yml")
				envFile := filepath.Join(wd, ".moltbot", "compose.env")

				bctx, cancel := context.WithTimeout(cmd.Context(), 15*time.Second)
				defer cancel()

				out, err := a.docker.ComposePS(bctx, dockercli.ComposePSOptions{
					WorkDir: wd,
					Files:   []string{composeFile},
					EnvFile: envFile,
					Project: project,
				})
				if err != nil {
					// Print output anyway to help debugging.
					fmt.Fprintln(cmd.OutOrStdout(), string(out))
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), string(out))
				return nil
			}

			bctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()

			st, err := a.docker.Inspect(bctx, a.cfg.Docker.Container)
			if err != nil {
				return err
			}
			b, _ := json.MarshalIndent(st, "", "  ")
			fmt.Fprintln(cmd.OutOrStdout(), string(b))
			return nil
		},
	}

	cmd.Flags().BoolVar(&useCompose, "compose", false, "use docker compose ps (reads .moltbot/docker-compose.yml)")
	cmd.Flags().StringVar(&project, "project", "", "docker compose project name (default from config compose.project)")
	return cmd
}

func newLogsCmd(a *app) *cobra.Command {
	var name string
	var follow bool
	var since string
	var tail int

	cmd := &cobra.Command{
		Use:   "logs",
		Short: "Show (or follow) docker logs",
		RunE: func(cmd *cobra.Command, args []string) error {
			if name == "" {
				name = a.cfg.Docker.Container
			}

			lctx := cmd.Context()
			var cancel context.CancelFunc
			if follow {
				lctx, cancel = context.WithCancel(lctx)
				defer cancel()
			}

			r, err := a.docker.Logs(lctx, name, dockercli.LogsOptions{
				Follow: follow,
				Since:  since,
				Tail:   tail,
			})
			if err != nil {
				return err
			}
			defer r.Close()

			_, _ = os.Stdout.ReadFrom(r)
			return nil
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "container name")
	cmd.Flags().BoolVarP(&follow, "follow", "f", true, "follow logs")
	cmd.Flags().StringVar(&since, "since", "", "since (e.g. 1h, 10m, RFC3339)")
	cmd.Flags().IntVar(&tail, "tail", 200, "tail lines (when following)")
	return cmd
}

func newServeCmd(a *app) *cobra.Command {
	var addr string

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start HTTP API + WebSocket log streaming",
		RunE: func(cmd *cobra.Command, args []string) error {
			if addr == "" {
				addr = a.cfg.Server.Addr
			}
			if addr == "" {
				addr = "127.0.0.1:8080"
			}

			wd, _ := os.Getwd()

			db, err := gormstore.Open(cmd.Context(), gormstore.Options{
				Driver: a.cfg.Database.Driver,
				DSN:    a.cfg.Database.DSN,
			})
			if err != nil {
				return err
			}
			// Server will Close() it on shutdown.

			srv := server.New(server.Options{
				Addr:           addr,
				Docker:         a.docker,
				Container:      a.cfg.Docker.Container,
				BuildCtx:       a.cfg.Repo.Dir,
				Image:          a.cfg.Docker.Image,
				Store:          db,
				MoltbotConfig:  a.cfgPath,
				WorkDir:        wd,
				ComposeProject: a.cfg.Compose.Project,
				Debug:          a.logLevel == "debug",
			})

			fmt.Fprintln(cmd.OutOrStdout(), "listening on http://"+addr)
			return srv.ListenAndServe(cmd.Context())
		},
	}

	cmd.Flags().StringVar(&addr, "addr", "", "listen address (host:port)")
	return cmd
}
