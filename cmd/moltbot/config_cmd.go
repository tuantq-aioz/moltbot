package main

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"moltbot/internal/config"
)

func newConfigCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Read/write moltbot config",
	}

	cmd.AddCommand(
		newConfigPathCmd(a),
		newConfigInitCmd(a),
		newConfigPrintCmd(a),
		newConfigExportDefaultCmd(),
		newConfigExportBoltbotDefaultCmd(),
		newConfigGetCmd(a),
		newConfigSetCmd(a),
	)

	return cmd
}

func newConfigPathCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "Print resolved config path",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintln(cmd.OutOrStdout(), a.cfgPath)
		},
	}
}

func newConfigInitCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Write config file with current values",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := config.EnsureDir(a.cfgPath); err != nil {
				return err
			}
			if err := config.Save(a.cfgPath, a.cfg); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "wrote", a.cfgPath)
			return nil
		},
	}
}

func newConfigPrintCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "print",
		Short: "Print config as JSON",
		RunE: func(cmd *cobra.Command, args []string) error {
			b, err := json.MarshalIndent(a.cfg, "", "  ")
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), string(b))
			return nil
		},
	}
}

func newConfigExportDefaultCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "export-default",
		Short: "Print default config JSON (template)",
		RunE: func(cmd *cobra.Command, args []string) error {
			c := config.Default()
			b, err := json.MarshalIndent(c, "", "  ")
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), string(b))
			return nil
		},
	}
}

func newConfigExportBoltbotDefaultCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "export-boltbot-default",
		Short: "Print Boltbot/OpenClaw default openclaw.json (template)",
		Long: `This exports the default OpenClaw (Boltbot) gateway config file ("openclaw.json").

It is meant to be written to the OpenClaw state dir, e.g. ~/.openclaw/openclaw.json (or the mounted container state dir).
`,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintln(cmd.OutOrStdout(), boltbotDefaultOpenClawJSON())
		},
	}
}

func boltbotDefaultOpenClawJSON() string {
	// Keep this minimal and schema-safe.
	// Tokens/secrets are passed via environment variables (e.g. OPENCLAW_GATEWAY_TOKEN, ANTHROPIC_API_KEY).
	return `{
  // Required to allow "openclaw gateway" to start without --allow-unconfigured
  gateway: {
    mode: "local",
  },

  // Good default inside docker too (HOME=/home/node)
  agents: {
    defaults: {
      workspace: "~/.openclaw/workspace",
    },
  },
}
`
}

func newConfigGetCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "get <key>",
		Short: "Get a config key (e.g. repo.dir, docker.image, docker.env.KEY)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			v, err := a.cfg.Get(args[0])
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), v)
			return nil
		},
	}
}

func newConfigSetCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Set a config key (persists to config file)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.cfg.Set(args[0], args[1]); err != nil {
				return err
			}
			if err := config.EnsureDir(a.cfgPath); err != nil {
				return err
			}
			if err := config.Save(a.cfgPath, a.cfg); err != nil {
				return err
			}
			return nil
		},
	}
}
