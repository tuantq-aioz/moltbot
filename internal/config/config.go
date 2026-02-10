package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
)

// Config is the top-level moltbot configuration, persisted as JSON.
//
// It is intentionally flat/simple so it can be manipulated via
// "moltbot config get/set" using dotted keys (e.g. "docker.image").
type Config struct {
	Repo struct {
		URL string `json:"url"`
		Dir string `json:"dir"`
	} `json:"repo"`

	Claude struct {
		APIKey string `json:"apiKey"`
	} `json:"claude"`

	// OpenAI API key (optional; used as fallback when creating instances).
	OpenAI struct {
		APIKey string `json:"apiKey"`
	} `json:"openai"`

	// Brave API key (optional; used as fallback when creating instances).
	Brave struct {
		APIKey string `json:"apiKey"`
	} `json:"brave"`

	// S3 / rclone config (optional; used for RCLONE_CONFIG_MOLTBOT_* env and mount in instances).
	S3 struct {
		AccessKeyID     string `json:"accessKeyId"`
		SecretAccessKey string `json:"secretAccessKey"`
		Endpoint        string `json:"endpoint"`
		Region          string `json:"region"`
		Provider        string `json:"provider"`
	} `json:"s3"`

	// Gwen AI provider settings.
	Gwen struct {
		// AuthURL is the OAuth / login URL for the Gwen AI provider.
		AuthURL string `json:"authUrl"`
	} `json:"gwen"`

	Boltbot struct {
		// DashboardToken is used to authenticate to your Boltbot dashboard.
		DashboardToken string `json:"dashboardToken"`
	} `json:"boltbot"`

	Database struct {
		Driver string `json:"driver"`
		DSN    string `json:"dsn"`
	} `json:"database"`

	Docker struct {
		Image      string            `json:"image"`
		Container  string            `json:"container"`
		Dockerfile string            `json:"dockerfile,omitempty"`
		Ports      []string          `json:"ports,omitempty"`
		Env        map[string]string `json:"env,omitempty"`
	} `json:"docker"`

	Compose struct {
		Project string `json:"project"`
	} `json:"compose"`

	OpenClaw struct {
		// DefaultModel is used when writing openclaw.json for new instances.
		DefaultModel string `json:"defaultModel"`
	} `json:"openclaw"`

	Server struct {
		Addr string `json:"addr"`
	} `json:"server"`
}

// Default returns an in-memory default configuration.
func Default() Config {
	var c Config
	c.Repo.URL = "https://github.com/openclaw/openclaw"
	c.Repo.Dir = "boltbot/openclaw"

	c.Claude.APIKey = ""
	c.OpenAI.APIKey = ""
	c.Brave.APIKey = ""
	c.S3.Provider = "Other"
	c.S3.Region = "us-east-1"
	c.Gwen.AuthURL = ""

	c.Compose.Project = "moltbot"
	c.OpenClaw.DefaultModel = "anthropic/claude-opus-4-5"

	c.Database.Driver = "sqlite"
	c.Database.DSN = defaultSQLiteDSN()

	c.Docker.Image = "boltbot-openclaw:local"
	c.Docker.Container = "boltbot-openclaw"
	c.Docker.Ports = []string{"18789:18789"}
	c.Docker.Env = map[string]string{}

	c.Server.Addr = "127.0.0.1:8080"

	return c
}

// DefaultPath returns the default config file path, e.g.
// ~/.config/moltbot/config.json.
func DefaultPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "moltbot", "config.json"), nil
}

// EnsureDir makes sure the directory that will contain cfgPath exists.
func EnsureDir(cfgPath string) error {
	dir := filepath.Dir(cfgPath)
	return os.MkdirAll(dir, 0o755)
}

// LoadOrDefault loads the config from cfgPath, or returns defaults if the
// file does not exist. It uses viper under the hood so future fields can
// be added without breaking older configs.
func LoadOrDefault(cfgPath string) (Config, error) {
	v := viper.New()
	applyDefaults(v, Default())
	v.SetConfigFile(cfgPath)
	v.SetConfigType("json")

	if err := v.ReadInConfig(); err != nil {
		var nf viper.ConfigFileNotFoundError
		if !errors.As(err, &nf) {
			return Config{}, fmt.Errorf("read config %s: %w", cfgPath, err)
		}
	}

	c := Default()
	if err := v.Unmarshal(&c); err != nil {
		return Config{}, fmt.Errorf("decode config %s: %w", cfgPath, err)
	}
	if c.Docker.Env == nil {
		c.Docker.Env = map[string]string{}
	}
	return c, nil
}

// Save writes the config back to cfgPath as JSON (pretty printed).
func Save(cfgPath string, c Config) error {
	v := viper.New()
	v.SetConfigType("json")
	setFromConfig(v, c)

	// Use viper's settings map as the serialized shape so we keep
	// compatibility with older configs.
	b, err := json.MarshalIndent(v.AllSettings(), "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(cfgPath, b, 0o644)
}

// Get implements dotted-key lookups used by `moltbot config get`.
func (c Config) Get(key string) (string, error) {
	switch key {
	case "repo.url":
		return c.Repo.URL, nil
	case "repo.dir":
		return c.Repo.Dir, nil
	case "claude.apiKey":
		return c.Claude.APIKey, nil
	case "openai.apiKey":
		return c.OpenAI.APIKey, nil
	case "brave.apiKey":
		return c.Brave.APIKey, nil
	case "s3.accessKeyId":
		return c.S3.AccessKeyID, nil
	case "s3.secretAccessKey":
		return c.S3.SecretAccessKey, nil
	case "s3.endpoint":
		return c.S3.Endpoint, nil
	case "s3.region":
		return c.S3.Region, nil
	case "s3.provider":
		return c.S3.Provider, nil
	case "gwen.authUrl":
		return c.Gwen.AuthURL, nil
	case "boltbot.dashboardToken":
		return c.Boltbot.DashboardToken, nil
	case "database.driver":
		return c.Database.Driver, nil
	case "database.dsn":
		return c.Database.DSN, nil
	case "docker.image":
		return c.Docker.Image, nil
	case "docker.container":
		return c.Docker.Container, nil
	case "docker.dockerfile":
		return c.Docker.Dockerfile, nil
	case "docker.ports":
		return strings.Join(c.Docker.Ports, ","), nil
	case "compose.project":
		return c.Compose.Project, nil
	case "openclaw.defaultModel":
		return c.OpenClaw.DefaultModel, nil
	case "server.addr":
		return c.Server.Addr, nil
	}

	if strings.HasPrefix(key, "docker.env.") {
		k := strings.TrimPrefix(key, "docker.env.")
		return c.Docker.Env[k], nil
	}
	return "", fmt.Errorf("unknown key %q", key)
}

// Set implements dotted-key mutation used by `moltbot config set`.
func (c *Config) Set(key, value string) error {
	switch key {
	case "repo.url":
		c.Repo.URL = value
		return nil
	case "repo.dir":
		c.Repo.Dir = value
		return nil
	case "claude.apiKey":
		c.Claude.APIKey = value
		return nil
	case "openai.apiKey":
		c.OpenAI.APIKey = value
		return nil
	case "brave.apiKey":
		c.Brave.APIKey = value
		return nil
	case "s3.accessKeyId":
		c.S3.AccessKeyID = value
		return nil
	case "s3.secretAccessKey":
		c.S3.SecretAccessKey = value
		return nil
	case "s3.endpoint":
		c.S3.Endpoint = value
		return nil
	case "s3.region":
		c.S3.Region = value
		return nil
	case "s3.provider":
		c.S3.Provider = value
		return nil
	case "gwen.authUrl":
		c.Gwen.AuthURL = value
		return nil
	case "boltbot.dashboardToken":
		c.Boltbot.DashboardToken = value
		return nil
	case "database.driver":
		c.Database.Driver = value
		return nil
	case "database.dsn":
		c.Database.DSN = value
		return nil
	case "docker.image":
		c.Docker.Image = value
		return nil
	case "docker.container":
		c.Docker.Container = value
		return nil
	case "docker.dockerfile":
		c.Docker.Dockerfile = value
		return nil
	case "docker.ports":
		c.Docker.Ports = splitCSV(value)
		return nil
	case "compose.project":
		c.Compose.Project = value
		return nil
	case "openclaw.defaultModel":
		c.OpenClaw.DefaultModel = value
		return nil
	case "server.addr":
		c.Server.Addr = value
		return nil
	}

	if strings.HasPrefix(key, "docker.env.") {
		if c.Docker.Env == nil {
			c.Docker.Env = map[string]string{}
		}
		k := strings.TrimPrefix(key, "docker.env.")
		if k == "" {
			return fmt.Errorf("invalid key %q", key)
		}
		c.Docker.Env[k] = value
		return nil
	}
	return fmt.Errorf("unknown key %q", key)
}

func splitCSV(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func applyDefaults(v *viper.Viper, c Config) {
	v.SetDefault("repo.url", c.Repo.URL)
	v.SetDefault("repo.dir", c.Repo.Dir)
	v.SetDefault("claude.apiKey", c.Claude.APIKey)
	v.SetDefault("openai.apiKey", c.OpenAI.APIKey)
	v.SetDefault("brave.apiKey", c.Brave.APIKey)
	v.SetDefault("s3.accessKeyId", c.S3.AccessKeyID)
	v.SetDefault("s3.secretAccessKey", c.S3.SecretAccessKey)
	v.SetDefault("s3.endpoint", c.S3.Endpoint)
	v.SetDefault("s3.region", c.S3.Region)
	v.SetDefault("s3.provider", c.S3.Provider)
	v.SetDefault("gwen.authUrl", c.Gwen.AuthURL)
	v.SetDefault("boltbot.dashboardToken", c.Boltbot.DashboardToken)
	v.SetDefault("database.driver", c.Database.Driver)
	v.SetDefault("database.dsn", c.Database.DSN)
	v.SetDefault("docker.image", c.Docker.Image)
	v.SetDefault("docker.container", c.Docker.Container)
	v.SetDefault("docker.dockerfile", c.Docker.Dockerfile)
	v.SetDefault("docker.ports", c.Docker.Ports)
	v.SetDefault("docker.env", c.Docker.Env)
	v.SetDefault("compose.project", c.Compose.Project)
	v.SetDefault("openclaw.defaultModel", c.OpenClaw.DefaultModel)
	v.SetDefault("server.addr", c.Server.Addr)
}

func setFromConfig(v *viper.Viper, c Config) {
	v.Set("repo.url", c.Repo.URL)
	v.Set("repo.dir", c.Repo.Dir)

	if strings.TrimSpace(c.Claude.APIKey) != "" {
		v.Set("claude.apiKey", c.Claude.APIKey)
	}
	if strings.TrimSpace(c.OpenAI.APIKey) != "" {
		v.Set("openai.apiKey", c.OpenAI.APIKey)
	}
	if strings.TrimSpace(c.Brave.APIKey) != "" {
		v.Set("brave.apiKey", c.Brave.APIKey)
	}
	if strings.TrimSpace(c.S3.AccessKeyID) != "" {
		v.Set("s3.accessKeyId", c.S3.AccessKeyID)
	}
	if strings.TrimSpace(c.S3.SecretAccessKey) != "" {
		v.Set("s3.secretAccessKey", c.S3.SecretAccessKey)
	}
	if strings.TrimSpace(c.S3.Endpoint) != "" {
		v.Set("s3.endpoint", c.S3.Endpoint)
	}
	if strings.TrimSpace(c.S3.Region) != "" {
		v.Set("s3.region", c.S3.Region)
	}
	if strings.TrimSpace(c.S3.Provider) != "" {
		v.Set("s3.provider", c.S3.Provider)
	}
	if strings.TrimSpace(c.Gwen.AuthURL) != "" {
		v.Set("gwen.authUrl", c.Gwen.AuthURL)
	}
	if strings.TrimSpace(c.Boltbot.DashboardToken) != "" {
		v.Set("boltbot.dashboardToken", c.Boltbot.DashboardToken)
	}

	v.Set("database.driver", c.Database.Driver)
	v.Set("database.dsn", c.Database.DSN)

	v.Set("docker.image", c.Docker.Image)
	v.Set("docker.container", c.Docker.Container)
	if strings.TrimSpace(c.Docker.Dockerfile) != "" {
		v.Set("docker.dockerfile", c.Docker.Dockerfile)
	}
	if len(c.Docker.Ports) > 0 {
		v.Set("docker.ports", c.Docker.Ports)
	}
	if len(c.Docker.Env) > 0 {
		v.Set("docker.env", c.Docker.Env)
	}

	v.Set("compose.project", c.Compose.Project)
	if strings.TrimSpace(c.OpenClaw.DefaultModel) != "" {
		v.Set("openclaw.defaultModel", c.OpenClaw.DefaultModel)
	}
	v.Set("server.addr", c.Server.Addr)
}

// defaultSQLiteDSN returns the default path for the SQLite DB, under the same
// config directory (e.g. ~/.config/moltbot/moltbot.db).
func defaultSQLiteDSN() string {
	base, err := os.UserConfigDir()
	if err != nil {
		// Fall back to local file if we can't resolve the user config dir.
		return "moltbot.db"
	}
	return filepath.Join(base, "moltbot", "moltbot.db")
}
