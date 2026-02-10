package compose

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Inputs struct {
	ProjectName   string
	RepoDirAbs    string
	Image         string
	ContainerName string
	Ports         []string

	// Secrets (required)
	ClaudeAPIKey   string
	DashboardToken string
	LogLevel       string
	// Optional per-instance OpenAI API key.
	OpenAIAPIKey string
	// Optional per-instance Brave API key.
	BraveAPIKey string

	// Optional S3/rclone: when set, RCLONE_CONFIG_MOLTBOT_* env vars are set and
	// the container entrypoint starts `rclone mount` at /home/node.
	RcloneS3 RcloneS3Config

	// Runtime dirs (host)
	OpenClawConfigDirAbs string
	WorkspaceDirAbs      string
}

// RcloneS3Config configures the rclone "moltbot" remote (S3) and optional mount at /home/node.
type RcloneS3Config struct {
	AccessKeyID     string
	SecretAccessKey string
	Endpoint        string
	Region          string
	Provider        string
}

// Enabled returns true only when all required S3 fields are set.
func (r RcloneS3Config) Enabled() bool {
	return r.AccessKeyID != "" && r.SecretAccessKey != "" &&
		r.Endpoint != "" && r.Region != "" && r.Provider != ""
}

type Generated struct {
	ComposeFile string
	EnvFile     string
}

func EnsureFiles(workDirAbs string, in Inputs) (Generated, error) {
	if workDirAbs == "" {
		return Generated{}, errors.New("compose: missing workDirAbs")
	}
	if in.RepoDirAbs == "" {
		return Generated{}, errors.New("compose: missing RepoDirAbs (clone the repo first)")
	}
	if _, err := os.Stat(in.RepoDirAbs); err != nil {
		if os.IsNotExist(err) {
			return Generated{}, fmt.Errorf("compose: repo dir not found: %s (run `moltbot clone` or fix repo.dir)", in.RepoDirAbs)
		}
		return Generated{}, err
	}
	if in.Image == "" {
		return Generated{}, errors.New("compose: missing Image")
	}
	if in.ContainerName == "" {
		return Generated{}, errors.New("compose: missing ContainerName")
	}
	if strings.TrimSpace(in.ClaudeAPIKey) == "" {
		return Generated{}, errors.New("missing Claude API key (set config key claude.apiKey or env ANTHROPIC_API_KEY)")
	}
	if strings.TrimSpace(in.DashboardToken) == "" {
		return Generated{}, errors.New("missing Boltbot dashboard token (set config key boltbot.dashboardToken or env BOLTBOT_DASHBOARD_TOKEN)")
	}
	if in.OpenClawConfigDirAbs == "" || in.WorkspaceDirAbs == "" {
		return Generated{}, errors.New("compose: missing runtime directories")
	}
	if in.ProjectName == "" {
		in.ProjectName = "moltbot"
	}

	dir := filepath.Join(workDirAbs, ".moltbot")
	return EnsureFilesAt(dir, in)
}

func EnsureFilesAt(outputDirAbs string, in Inputs) (Generated, error) {
	if strings.TrimSpace(outputDirAbs) == "" {
		return Generated{}, errors.New("compose: missing outputDirAbs")
	}
	if err := os.MkdirAll(outputDirAbs, 0o755); err != nil {
		return Generated{}, err
	}

	composeFile := filepath.Join(outputDirAbs, "docker-compose.yml")
	envFile := filepath.Join(outputDirAbs, "compose.env")

	if err := os.MkdirAll(in.OpenClawConfigDirAbs, 0o755); err != nil {
		return Generated{}, err
	}
	if err := os.MkdirAll(in.WorkspaceDirAbs, 0o755); err != nil {
		return Generated{}, err
	}

	composeYAML := renderCompose(in)
	if err := os.WriteFile(composeFile, []byte(composeYAML), 0o644); err != nil {
		return Generated{}, err
	}

	env := renderEnv(in)
	if err := os.WriteFile(envFile, []byte(env), 0o600); err != nil {
		return Generated{}, err
	}

	return Generated{ComposeFile: composeFile, EnvFile: envFile}, nil
}

func renderCompose(in Inputs) string {
	portsYAML := ""
	for _, p := range in.Ports {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		portsYAML += fmt.Sprintf("      - %q\n", p)
	}
	if portsYAML == "" {
		portsYAML = "      - \"18789:18789\"\n"
	}

	envYAML := `      - HOME=/home/node
      - TERM=xterm-256color
      - ANTHROPIC_API_KEY=${ANTHROPIC_API_KEY}
      - BOLTBOT_DASHBOARD_TOKEN=${BOLTBOT_DASHBOARD_TOKEN}
      - OPENCLAW_GATEWAY_TOKEN=${OPENCLAW_GATEWAY_TOKEN}
      - OPENAI_API_KEY=${OPENAI_API_KEY}
      - BRAVE_API_KEY=${BRAVE_API_KEY}
      - LOG_LEVEL=${LOG_LEVEL}`
	if in.RcloneS3.Enabled() {
		envYAML += `
      - RCLONE_CONFIG_MOLTBOT_TYPE=s3
      - RCLONE_CONFIG_MOLTBOT_ACCESS_KEY_ID=${RCLONE_CONFIG_MOLTBOT_ACCESS_KEY_ID}
      - RCLONE_CONFIG_MOLTBOT_SECRET_ACCESS_KEY=${RCLONE_CONFIG_MOLTBOT_SECRET_ACCESS_KEY}
      - RCLONE_CONFIG_MOLTBOT_REGION=${RCLONE_CONFIG_MOLTBOT_REGION}
      - RCLONE_CONFIG_MOLTBOT_PROVIDER=${RCLONE_CONFIG_MOLTBOT_PROVIDER}`
		if in.RcloneS3.Endpoint != "" {
			envYAML += `
      - RCLONE_CONFIG_MOLTBOT_ENDPOINT=${RCLONE_CONFIG_MOLTBOT_ENDPOINT}`
		}
	}

	// Same command with or without S3. When S3 is enabled, the image entrypoint starts rclone
	// mount in the background and waits for readiness before exec'ing this command.
	commandYAML := `    command:
      [
        "node",
        "dist/index.js",
        "gateway",
        "--allow-unconfigured",
        "--bind",
        "lan",
        "--port",
        "18789"
      ]`

	// Note: we intentionally keep configuration minimal and let Cloudflare Tunnel
	// settings live in the Cloudflare dashboard attached to the token.
	tpl := strings.TrimSpace(`
name: %s
services:
  boltbot-gateway:
    image: %s
    container_name: %s
    build:
      context: %s
    restart: unless-stopped
    ports:
%s
    environment:
`+envYAML+`
    init: true
%s
`+commandYAML+`
`) + "\n"

	extraYAML := ""
	if in.RcloneS3.Enabled() {
		// FUSE mount inside container can require disabling AppArmor/Seccomp profiles on some hosts.
		extraYAML = "    cap_add:\n      - SYS_ADMIN\n    devices:\n      - /dev/fuse:/dev/fuse\n    security_opt:\n      - apparmor:unconfined\n      - seccomp:unconfined\n"
	}
	return fmt.Sprintf(tpl,
		yamlSafe(in.ProjectName),
		yamlSafe(in.Image),
		yamlSafe(in.ContainerName),
		yamlSafe(in.RepoDirAbs),
		portsYAML,
		extraYAML,
	)
}

func renderEnv(in Inputs) string {
	// Keep this file minimal; docker compose will also accept env overrides from the shell.
	s := strings.TrimSpace(fmt.Sprintf(`
ANTHROPIC_API_KEY=%s
BOLTBOT_DASHBOARD_TOKEN=%s
OPENCLAW_GATEWAY_TOKEN=%s
OPENAI_API_KEY=%s
BRAVE_API_KEY=%s
LOG_LEVEL=%s
`, escapeEnv(in.ClaudeAPIKey), escapeEnv(in.DashboardToken), escapeEnv(in.DashboardToken), escapeEnv(in.OpenAIAPIKey), escapeEnv(in.BraveAPIKey), escapeEnv(defaultIfEmpty(in.LogLevel, "info"))))
	if in.RcloneS3.Enabled() {
		s += fmt.Sprintf(`
RCLONE_CONFIG_MOLTBOT_ACCESS_KEY_ID=%s
RCLONE_CONFIG_MOLTBOT_SECRET_ACCESS_KEY=%s
RCLONE_CONFIG_MOLTBOT_REGION=%s
RCLONE_CONFIG_MOLTBOT_PROVIDER=%s
`, escapeEnv(in.RcloneS3.AccessKeyID), escapeEnv(in.RcloneS3.SecretAccessKey), escapeEnv(defaultIfEmpty(in.RcloneS3.Region, "us-east-1")), escapeEnv(defaultIfEmpty(in.RcloneS3.Provider, "Other")))
		if in.RcloneS3.Endpoint != "" {
			s += fmt.Sprintf("RCLONE_CONFIG_MOLTBOT_ENDPOINT=%s\n", escapeEnv(in.RcloneS3.Endpoint))
		}
	}
	return s + "\n"
}

func escapeEnv(s string) string {
	// Keep it simple: prevent newlines from breaking env file.
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	return s
}

func yamlSafe(s string) string {
	// We only ever inject into quoted YAML scalars or paths; strip newlines.
	return escapeEnv(s)
}

func defaultIfEmpty(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}
