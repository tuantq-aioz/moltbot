package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"moltbot/internal/compose"
	"moltbot/internal/config"
	"moltbot/internal/dockercli"
	"moltbot/internal/store"
)

type Options struct {
	Addr           string
	Docker         *dockercli.Client
	Container      string
	BuildCtx       string
	Image          string
	Store          store.Store
	MoltbotConfig  string // path to moltbot config.json
	WorkDir        string // repo working dir that holds .moltbot/
	ComposeFile    string // optional; defaults to <WorkDir>/.moltbot/docker-compose.yml
	ComposeEnv     string // optional; defaults to <WorkDir>/.moltbot/compose.env
	ComposeProject string // optional; defaults to config compose.project
	Debug          bool   // if true, enable verbose HTTP logging
}

type Server struct {
	opts   Options
	hubs   map[string]*logHub
	hubsMu sync.Mutex
}

func New(o Options) *Server {
	return &Server{
		opts: o,
		hubs: map[string]*logHub{},
	}
}

func (s *Server) ListenAndServe(ctx context.Context) error {
	if s.opts.Docker == nil {
		return errors.New("server: missing docker client")
	}
	if s.opts.Addr == "" {
		s.opts.Addr = "127.0.0.1:8080"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/ui", s.handleUI)
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/db/health", s.handleDBHealth)
	mux.HandleFunc("/api/docker/status", s.handleDockerStatus)
	mux.HandleFunc("/api/docker/build", s.handleDockerBuild)
	mux.HandleFunc("/api/docker/run", s.handleDockerRun)
	mux.HandleFunc("/api/docker/stop", s.handleDockerStop)
	mux.HandleFunc("/api/instances/create", s.handleInstanceCreate)
	mux.HandleFunc("/api/instances/list", s.handleInstanceList)
	mux.HandleFunc("/api/boltbot/token", s.handleBoltbotToken)
	mux.HandleFunc("/api/boltbot/pairing/requests", s.handlePairingRequests)
	mux.HandleFunc("/api/boltbot/pairing/approve", s.handlePairingApprove)
	mux.HandleFunc("/api/boltbot/restart", s.handleBoltbotRestart)
	mux.HandleFunc("/api/gwen/auth-url", s.handleGwenAuthURL)
	mux.HandleFunc("/ws/logs", s.handleWSLogs)
	mux.HandleFunc("/ws/term", s.handleWSTerm)

	var handler http.Handler = mux
	if s.opts.Debug {
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			log.Printf("[serve debug] %s %s from %s", r.Method, r.URL.String(), r.RemoteAddr)
			mux.ServeHTTP(w, r)
			log.Printf("[serve debug] done %s %s in %s", r.Method, r.URL.String(), time.Since(start).String())
		})
	}

	srv := &http.Server{
		Addr:              s.opts.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ln, err := net.Listen("tcp", s.opts.Addr)
	if err != nil {
		return err
	}

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	select {
	case <-ctx.Done():
		shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shCtx)
		s.closeAllHubs()
		if s.opts.Store != nil {
			_ = s.opts.Store.Close()
		}
		return ctx.Err()
	case err := <-errCh:
		s.closeAllHubs()
		if s.opts.Store != nil {
			_ = s.opts.Store.Close()
		}
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/ui", http.StatusFound)
}

func (s *Server) handleUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("content-type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(uiHTML))
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"addr":      s.opts.Addr,
		"container": s.opts.Container,
		"image":     s.opts.Image,
		"buildCtx":  s.opts.BuildCtx,
		"ui":        "/ui",
		"db": map[string]any{
			"enabled": s.opts.Store != nil,
		},
	})
}

func (s *Server) handleDBHealth(w http.ResponseWriter, r *http.Request) {
	if s.opts.Store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "db not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := s.opts.Store.Health(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDockerStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	st, err := s.opts.Docker.Inspect(ctx, s.opts.Container)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error(), "status": st})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": st})
}

func (s *Server) handleDockerBuild(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Minute)
	defer cancel()

	type req struct {
		ContextDir string `json:"contextDir,omitempty"`
		Tag        string `json:"tag,omitempty"`
		Dockerfile string `json:"dockerfile,omitempty"`
	}
	var body req
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.ContextDir == "" {
		body.ContextDir = s.opts.BuildCtx
	}
	if body.Tag == "" {
		body.Tag = s.opts.Image
	}

	if err := s.opts.Docker.Build(ctx, dockercli.BuildOptions{
		ContextDir: body.ContextDir,
		Tag:        body.Tag,
		Dockerfile: body.Dockerfile,
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDockerRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()

	type req struct {
		Image      string            `json:"image,omitempty"`
		Name       string            `json:"name,omitempty"`
		Detach     *bool             `json:"detach,omitempty"`
		AutoRemove *bool             `json:"rm,omitempty"`
		Ports      []string          `json:"ports,omitempty"`
		Env        map[string]string `json:"env,omitempty"`
		Args       []string          `json:"args,omitempty"`
	}
	var body req
	_ = json.NewDecoder(r.Body).Decode(&body)

	image := s.opts.Image
	if body.Image != "" {
		image = body.Image
	}
	name := s.opts.Container
	if body.Name != "" {
		name = body.Name
	}
	detach := true
	if body.Detach != nil {
		detach = *body.Detach
	}
	rm := false
	if body.AutoRemove != nil {
		rm = *body.AutoRemove
	}

	if err := s.opts.Docker.Run(ctx, dockercli.RunOptions{
		Image:      image,
		Name:       name,
		Detach:     detach,
		AutoRemove: rm,
		Ports:      body.Ports,
		Env:        body.Env,
		Args:       body.Args,
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDockerStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()

	type req struct {
		Name string `json:"name,omitempty"`
		Rm   *bool  `json:"rm,omitempty"`
	}
	var body req
	_ = json.NewDecoder(r.Body).Decode(&body)
	name := s.opts.Container
	if body.Name != "" {
		name = body.Name
	}
	rm := true
	if body.Rm != nil {
		rm = *body.Rm
	}

	if err := s.opts.Docker.Stop(ctx, name); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if rm {
		_ = s.opts.Docker.Remove(ctx, name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleBoltbotToken(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// Never return the raw token.
		cfg, _ := config.LoadOrDefault(s.opts.MoltbotConfig)
		has := strings.TrimSpace(cfg.Boltbot.DashboardToken) != ""
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "set": has})
		return
	case http.MethodPost:
		type req struct {
			Token string `json:"token"`
		}
		var body req
		_ = json.NewDecoder(r.Body).Decode(&body)
		tok := strings.TrimSpace(body.Token)
		if tok == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing token"})
			return
		}
		if s.opts.MoltbotConfig == "" {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "server not configured with moltbot config path"})
			return
		}

		cfg, err := config.LoadOrDefault(s.opts.MoltbotConfig)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		cfg.Boltbot.DashboardToken = tok
		// Keep the gateway token aligned with dashboard token via compose.env rewrite.
		if err := config.EnsureDir(s.opts.MoltbotConfig); err == nil {
			_ = config.Save(s.opts.MoltbotConfig, cfg)
		}
		if err := s.rewriteComposeEnvToken(tok); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "restartRequired": true})
		return
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
}

// handleGwenAuthURL triggers a Qwen (Gwen AI) provider login inside the
// gateway container (or a specific instance container) and returns the
// auth URL printed by the OpenClaw CLI.
func (s *Server) handleGwenAuthURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	instID := strings.TrimSpace(r.URL.Query().Get("instanceId"))
	if strings.ContainsAny(instID, " \t\n/\\") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid instanceId"})
		return
	}

	// Choose which container to target: main gateway or per-instance.
	container := s.opts.Container
	if instID != "" {
		container = "boltbot-" + instID
	}

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()

	// Step 1: ensure the qwen-portal-auth plugin is enabled for this instance.
	if s.opts.Docker == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "docker client missing"})
		return
	}
	if out, err := s.execOpenClawInContainer(ctx, container, "plugins", "enable", "qwen-portal-auth"); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":         false,
			"error":      err.Error(),
			"raw":        string(out),
			"step":       "plugins enable qwen-portal-auth",
			"instanceId": instID,
		})
		return
	}

	// Step 2: restart the gateway container so the plugin is fully active.
	if err := s.opts.Docker.Restart(ctx, container); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":         false,
			"error":      err.Error(),
			"step":       "restart container",
			"instanceId": instID,
		})
		return
	}

	// Step 3: run (with TTY): node dist/index.js models auth login --provider qwen-portal --set-default
	args := []string{
		"node", "dist/index.js",
		"models", "auth", "login",
		"--provider", "qwen-portal",
		"--set-default",
	}
	rc, err := s.opts.Docker.ExecStream(ctx, dockercli.ExecOptions{
		Container: container,
		TTY:       true,  // models auth login requires an interactive TTY
		Stdin:     false, // we don't need to pass stdin from this HTTP call
		Args:      args,
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":         false,
			"error":      err.Error(),
			"instanceId": instID,
		})
		return
	}
	defer rc.Close()

	// Fan out stdout/stderr over the instance's log WebSocket hub while
	// buffering output so we can extract the auth URL and return it.
	raw, err := s.streamLogsToHub(container, rc)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":         false,
			"error":      err.Error(),
			"instanceId": instID,
		})
		return
	}

	// Best-effort: extract the first HTTP(S) URL from the CLI output.
	re := regexp.MustCompile(`https?://[^\s"'<>]+`)
	authURL := ""
	if m := re.FindString(raw); m != "" {
		authURL = m
	}

	resp := map[string]any{
		"ok":         true,
		"instanceId": instID,
		"raw":        raw,
	}
	if authURL != "" {
		resp["authUrl"] = authURL
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handlePairingRequests(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	instID := strings.TrimSpace(r.URL.Query().Get("instanceId"))
	if strings.ContainsAny(instID, " \t\n/\\") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid instanceId"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	container := s.opts.Container
	if instID != "" {
		container = "boltbot-" + instID
	}

	out, err := s.execOpenClawInContainer(ctx, container, "devices", "list", "--json")
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error(), "raw": string(out), "instanceId": instID})
		return
	}
	// Pass through JSON if possible.
	var payload any
	if err := json.Unmarshal(out, &payload); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "instanceId": instID, "raw": string(out)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "instanceId": instID, "data": payload})
}

func (s *Server) handlePairingApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	type req struct {
		RequestID  string `json:"requestId"`
		InstanceID string `json:"instanceId,omitempty"`
	}
	var body req
	_ = json.NewDecoder(r.Body).Decode(&body)
	id := strings.TrimSpace(body.RequestID)
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing requestId"})
		return
	}

	instID := strings.TrimSpace(body.InstanceID)
	if strings.ContainsAny(instID, " \t\n/\\") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid instanceId"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	container := s.opts.Container
	if instID != "" {
		container = "boltbot-" + instID
	}

	out, err := s.execOpenClawInContainer(ctx, container, "devices", "approve", id)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error(), "raw": string(out), "instanceId": instID})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "instanceId": instID, "raw": string(out)})
}

func (s *Server) handleBoltbotRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()

	// Prefer compose restart if compose file exists.
	cfile, cenv := s.composePaths()
	if cfile != "" {
		if _, err := os.Stat(cfile); err == nil {
			_ = s.opts.Docker.ComposeRestart(ctx, dockercli.ComposeRestartOptions{
				WorkDir:  s.opts.WorkDir,
				Files:    []string{cfile},
				EnvFile:  cenv,
				Project:  s.composeProject(),
				Services: []string{},
			})
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
	}
	// Fallback: docker restart container name.
	if err := s.opts.Docker.Restart(ctx, s.opts.Container); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- instances (spawn dashboards) ----

type instanceInfo struct {
	ID        string `json:"id"`
	Project   string `json:"project"`
	Container string `json:"container"`
	HostPort  int    `json:"hostPort"`
	URL       string `json:"url"`
}

func (s *Server) handleInstanceCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	type req struct {
		ID           string `json:"id"`
		LogLevel     string `json:"logLevel,omitempty"`
		Token        string `json:"token,omitempty"`
		ClaudeAPIKey string `json:"claudeApiKey,omitempty"`
		OpenAIAPIKey string `json:"openaiApiKey,omitempty"`
		BraveAPIKey  string `json:"braveApiKey,omitempty"`
		S3Key        string `json:"s3Key,omitempty"`
		S3Secret     string `json:"s3Secret,omitempty"`
		S3Endpoint   string `json:"s3Endpoint,omitempty"`
		S3Region     string `json:"s3Region,omitempty"`
		S3Provider   string `json:"s3Provider,omitempty"`
	}
	var body req
	_ = json.NewDecoder(r.Body).Decode(&body)
	id := strings.TrimSpace(body.ID)
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing id"})
		return
	}
	if strings.ContainsAny(id, " \t\n/\\") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid id"})
		return
	}

	cfg, err := config.LoadOrDefault(s.opts.MoltbotConfig)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	hostPort, err := pickFreePort()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	token := strings.TrimSpace(body.Token)
	if token == "" {
		var genErr error
		token, genErr = randomToken()
		if genErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": genErr.Error()})
			return
		}
	}

	project := "moltbot-" + id
	container := "boltbot-" + id

	baseCfg, err := os.UserConfigDir()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	instDir := filepath.Join(baseCfg, "moltbot", "instances", id)
	stateDir := filepath.Join(instDir, "openclaw")
	workspaceDir := filepath.Join(instDir, "workspace")
	outDir := filepath.Join(instDir, ".moltbot")

	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := os.MkdirAll(workspaceDir, 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	// Resolve API keys early so we can set default model in openclaw.json.
	claudeKey := strings.TrimSpace(body.ClaudeAPIKey)
	if claudeKey == "" {
		claudeKey = cfg.Claude.APIKey
	}
	openAIKey := strings.TrimSpace(body.OpenAIAPIKey)
	if openAIKey == "" {
		openAIKey = cfg.OpenAI.APIKey
	}
	braveKey := strings.TrimSpace(body.BraveAPIKey)
	if braveKey == "" {
		braveKey = cfg.Brave.APIKey
	}
	rcloneS3 := compose.RcloneS3Config{
		AccessKeyID:     strings.TrimSpace(body.S3Key),
		SecretAccessKey: strings.TrimSpace(body.S3Secret),
		Endpoint:        strings.TrimSpace(body.S3Endpoint),
		Region:          strings.TrimSpace(body.S3Region),
		Provider:        strings.TrimSpace(body.S3Provider),
	}
	if rcloneS3.AccessKeyID == "" {
		rcloneS3.AccessKeyID = cfg.S3.AccessKeyID
	}
	if rcloneS3.SecretAccessKey == "" {
		rcloneS3.SecretAccessKey = cfg.S3.SecretAccessKey
	}
	if rcloneS3.Endpoint == "" {
		rcloneS3.Endpoint = cfg.S3.Endpoint
	}
	if rcloneS3.Region == "" {
		rcloneS3.Region = cfg.S3.Region
	}
	if rcloneS3.Provider == "" {
		rcloneS3.Provider = cfg.S3.Provider
	}
	if rcloneS3.Provider == "" {
		rcloneS3.Provider = "Other"
	}
	// S3: if any field is set, all are required.
	if rcloneS3.AccessKeyID != "" || rcloneS3.SecretAccessKey != "" || rcloneS3.Endpoint != "" || rcloneS3.Region != "" || rcloneS3.Provider != "" {
		if rcloneS3.AccessKeyID == "" || rcloneS3.SecretAccessKey == "" || rcloneS3.Endpoint == "" || rcloneS3.Region == "" || rcloneS3.Provider == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":    false,
				"error": "when S3 is configured, all fields are required: s3Key, s3Secret, s3Endpoint, s3Region, s3Provider",
			})
			return
		}
	}

	defaultModel := strings.TrimSpace(cfg.OpenClaw.DefaultModel)
	if defaultModel == "" {
		if openAIKey != "" {
			defaultModel = "openai/gpt-4o-mini"
		} else {
			defaultModel = "anthropic/claude-opus-4-5"
		}
	}

	// Minimal openclaw.json: gateway.mode=local; set default model from moltbot config
	// (with OpenAI/Claude fallback for backward compatibility).
	openclawCfgPath := filepath.Join(stateDir, "openclaw.json")
	if _, err := os.Stat(openclawCfgPath); os.IsNotExist(err) {
		_ = os.WriteFile(openclawCfgPath, []byte(defaultOpenClawConfigJSON5(defaultModel)), 0o644)
	}

	repoAbs := s.opts.BuildCtx
	if !filepath.IsAbs(repoAbs) && strings.TrimSpace(s.opts.WorkDir) != "" {
		repoAbs = filepath.Join(s.opts.WorkDir, repoAbs)
	}
	repoAbs, _ = filepath.Abs(repoAbs)

	ll := strings.TrimSpace(body.LogLevel)
	if ll == "" {
		ll = "info"
	}

	gen, err := compose.EnsureFilesAt(outDir, compose.Inputs{
		ProjectName:          project,
		RepoDirAbs:           repoAbs,
		Image:                cfg.Docker.Image,
		ContainerName:        container,
		Ports:                []string{fmt.Sprintf("%d:18789", hostPort)},
		ClaudeAPIKey:         claudeKey,
		DashboardToken:       token,
		LogLevel:             ll,
		OpenAIAPIKey:         openAIKey,
		BraveAPIKey:          braveKey,
		RcloneS3:             rcloneS3,
		OpenClawConfigDirAbs: stateDir,
		WorkspaceDirAbs:      workspaceDir,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	if err := s.opts.Docker.ComposeUp(ctx, dockercli.ComposeUpOptions{
		WorkDir: instDir,
		Files:   []string{gen.ComposeFile},
		EnvFile: gen.EnvFile,
		Project: project,
		Detach:  true,
		Build:   true,
	}); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	url := fmt.Sprintf("http://127.0.0.1:%d/", hostPort)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"instance": instanceInfo{
			ID:        id,
			Project:   project,
			Container: container,
			HostPort:  hostPort,
			URL:       url,
		},
		"token": token,
	})
}

func (s *Server) handleInstanceList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	baseCfg, err := os.UserConfigDir()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	root := filepath.Join(baseCfg, "moltbot", "instances")
	ents, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "instances": []instanceInfo{}})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	out := make([]instanceInfo, 0, len(ents))
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		out = append(out, instanceInfo{ID: e.Name()})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "instances": out})
}

func pickFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	_, portStr, ok := strings.Cut(ln.Addr().String(), ":")
	if !ok {
		return 0, fmt.Errorf("unexpected addr: %s", ln.Addr().String())
	}
	var p int
	if _, err := fmt.Sscanf(portStr, "%d", &p); err != nil {
		return 0, err
	}
	return p, nil
}

func randomToken() (string, error) {
	// 32 bytes base64url => 43 chars.
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// defaultOpenClawConfigJSON5 returns minimal openclaw.json with explicit primary model.
func defaultOpenClawConfigJSON5(defaultModel string) string {
	model := strings.TrimSpace(defaultModel)
	if model == "" {
		model = "anthropic/claude-opus-4-5"
	}
	return fmt.Sprintf(`{
  gateway: { mode: "local" },
  agents: { defaults: { workspace: "~/.openclaw/workspace", model: { primary: %q } } },
}
`, model)
}

func (s *Server) execOpenClaw(ctx context.Context, args ...string) ([]byte, error) {
	return s.execOpenClawInContainer(ctx, s.opts.Container, args...)
}

func (s *Server) execOpenClawInContainer(ctx context.Context, container string, args ...string) ([]byte, error) {
	if s.opts.Docker == nil {
		return nil, errors.New("docker client missing")
	}
	if strings.TrimSpace(container) == "" {
		return nil, errors.New("container name missing")
	}
	// Run inside the gateway container: node dist/index.js <args...>
	cmdArgs := append([]string{"node", "dist/index.js"}, args...)
	rc, err := s.opts.Docker.ExecStream(ctx, dockercli.ExecOptions{
		Container: container,
		TTY:       false,
		Stdin:     false,
		Args:      cmdArgs,
	})
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	raw, err := s.streamLogsToHub(container, rc)
	return []byte(raw), err
}

func (s *Server) composeProject() string {
	if strings.TrimSpace(s.opts.ComposeProject) != "" {
		return s.opts.ComposeProject
	}
	cfg, err := config.LoadOrDefault(s.opts.MoltbotConfig)
	if err == nil && strings.TrimSpace(cfg.Compose.Project) != "" {
		return cfg.Compose.Project
	}
	return "moltbot"
}

func (s *Server) composePaths() (composeFile, envFile string) {
	wd := strings.TrimSpace(s.opts.WorkDir)
	if wd == "" {
		if d, err := os.Getwd(); err == nil {
			wd = d
		}
	}
	composeFile = strings.TrimSpace(s.opts.ComposeFile)
	if composeFile == "" && wd != "" {
		composeFile = filepath.Join(wd, ".moltbot", "docker-compose.yml")
	}
	envFile = strings.TrimSpace(s.opts.ComposeEnv)
	if envFile == "" && wd != "" {
		envFile = filepath.Join(wd, ".moltbot", "compose.env")
	}
	return composeFile, envFile
}

func (s *Server) rewriteComposeEnvToken(tok string) error {
	if tok == "" {
		return nil
	}
	_, envFile := s.composePaths()
	if envFile == "" {
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(envFile), 0o755)

	// Read existing env file (if any) and replace/add keys.
	raw, _ := os.ReadFile(envFile)
	lines := strings.Split(string(raw), "\n")
	set := map[string]string{}
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		k, v, ok := strings.Cut(ln, "=")
		if !ok {
			continue
		}
		set[k] = v
	}
	set["BOLTBOT_DASHBOARD_TOKEN"] = tok
	set["OPENCLAW_GATEWAY_TOKEN"] = tok

	// Preserve other known keys if present.
	out := ""
	order := []string{"ANTHROPIC_API_KEY", "BOLTBOT_DASHBOARD_TOKEN", "OPENCLAW_GATEWAY_TOKEN", "LOG_LEVEL"}
	for _, k := range order {
		if v, ok := set[k]; ok && strings.TrimSpace(v) != "" {
			out += fmt.Sprintf("%s=%s\n", k, v)
			delete(set, k)
		}
	}
	// Append any other keys.
	for k, v := range set {
		if strings.TrimSpace(v) == "" {
			continue
		}
		out += fmt.Sprintf("%s=%s\n", k, v)
	}
	if out == "" {
		out = fmt.Sprintf("BOLTBOT_DASHBOARD_TOKEN=%s\nOPENCLAW_GATEWAY_TOKEN=%s\n", tok, tok)
	}
	return writeFile0600(envFile, []byte(out))
}

func writeFile0600(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

func (s *Server) handleWSLogs(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	instID := strings.TrimSpace(r.URL.Query().Get("instanceId"))
	container := strings.TrimSpace(r.URL.Query().Get("container"))
	if container == "" {
		if instID != "" {
			container = "boltbot-" + instID
		} else {
			container = s.opts.Container
		}
	}
	if strings.TrimSpace(container) == "" {
		_ = conn.Close()
		return
	}

	h := s.getOrCreateHub(container)
	h.Add(conn)
}

// handleWSTerm attaches the client WebSocket to the log hub for the given
// container/instance. The hub receives raw bytes from running docker exec
// commands (via streamLogsToHub), which makes this endpoint suitable for
// consumption by a terminal emulator component in the browser (e.g. xterm.js).
func (s *Server) handleWSTerm(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	instID := strings.TrimSpace(r.URL.Query().Get("instanceId"))
	container := s.opts.Container
	if instID != "" {
		container = "boltbot-" + instID
	}
	if strings.TrimSpace(container) == "" {
		_ = conn.Close()
		return
	}

	// Attach this WebSocket connection to the log hub so it receives raw
	// bytes that are pushed from docker exec calls via streamLogsToHub.
	h := s.getOrCreateHub(container)
	h.Add(conn)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) getOrCreateHub(container string) *logHub {
	s.hubsMu.Lock()
	defer s.hubsMu.Unlock()
	if s.hubs == nil {
		s.hubs = map[string]*logHub{}
	}
	if h, ok := s.hubs[container]; ok {
		return h
	}
	h := newLogHub(s.opts.Docker, container)
	s.hubs[container] = h
	return h
}

func (s *Server) closeAllHubs() {
	s.hubsMu.Lock()
	defer s.hubsMu.Unlock()
	for _, h := range s.hubs {
		h.Close()
	}
	s.hubs = map[string]*logHub{}
}

// ansiRegexp strips common ANSI escape sequences (CSI / OSC) from logs so the
// browser output matches a clean terminal view.
var ansiRegexp = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b][^\a]*(\a|\x07)`)

func stripANSI(s string) string {
	// First remove well-formed escape sequences, then drop any stray ESC bytes.
	clean := ansiRegexp.ReplaceAllString(s, "")
	clean = strings.ReplaceAll(clean, "\x1b", "")
	return clean
}

// isSpinnerLine returns true if the line is made only of spinner glyphs
// (common terminal spinners) and whitespace. We drop these from browser logs
// so users see the meaningful text like "Starting Qwen OAuth…" instead of the
// raw spinner control characters.
func isSpinnerLine(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, r := range s {
		switch r {
		case '◐', '◑', '◒', '◓', '◔', '◕':
			// ok
		default:
			return false
		}
	}
	return true
}

// streamLogsToHub reads from r, streams the raw output bytes to the WebSocket
// log hub for the given container (so a terminal.js/xterm.js client can render
// it), and returns the full raw output as a string.
func (s *Server) streamLogsToHub(container string, r io.Reader) (string, error) {
	hub := s.getOrCreateHub(container)
	var buf bytes.Buffer
	tmp := make([]byte, 4096)
	for {
		n, readErr := r.Read(tmp)
		if n > 0 {
			chunk := tmp[:n]
			// Accumulate raw output for the caller.
			buf.Write(chunk)

			// Broadcast a copy of the raw chunk so WebSocket clients (e.g.
			// terminal.js/xterm.js) see the same stream as a terminal.
			cp := make([]byte, len(chunk))
			copy(cp, chunk)
			hub.Broadcast(cp)
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				return buf.String(), readErr
			}
			break
		}
	}
	return buf.String(), nil
}

const uiHTML = `<!doctype html>
<html>
  <head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <title>moltbot • pairing + token</title>
    <link rel="stylesheet" href="https://unpkg.com/xterm/css/xterm.css" />
    <script src="https://unpkg.com/xterm/lib/xterm.js"></script>
    <style>
      body { font-family: ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, Ubuntu, Cantarell, Noto Sans, Arial; margin: 24px; max-width: 900px; }
      h1 { margin: 0 0 12px; font-size: 20px; }
      .row { display: flex; gap: 12px; align-items: center; flex-wrap: wrap; }
      input { padding: 8px 10px; width: 420px; max-width: 100%; }
      button { padding: 8px 12px; cursor: pointer; }
      pre { background: #0b1020; color: #d7e2ff; padding: 12px; border-radius: 8px; overflow: auto; }
      .card { border: 1px solid #e5e7eb; padding: 12px; border-radius: 10px; margin: 12px 0; }
      .muted { color: #6b7280; }
      .err { color: #b91c1c; }
      .ok { color: #047857; }
      code { background: #f3f4f6; padding: 2px 6px; border-radius: 6px; }
    </style>
  </head>
  <body>
    <h1>moltbot management</h1>
    <div class="card">
      <div class="row">
        <strong>Dashboard/Gateway token</strong>
        <span id="tokenStatus" class="muted"></span>
      </div>
      <div class="row" style="margin-top:10px">
        <input id="tokenInput" placeholder="Paste token (will be saved; not displayed back)" />
        <button id="saveToken">Save token</button>
        <button id="restart">Restart gateway</button>
      </div>
      <div id="tokenMsg" class="muted" style="margin-top:8px"></div>
    </div>

    <div class="card">
      <div class="row">
        <strong>Gwen AI provider</strong>
        <button id="gwenShow">Show auth URL</button>
      </div>
      <div class="row" style="margin-top:10px">
        <input id="gwenInstanceId" placeholder="optional: instance id (e.g. user-123; blank = base URL)" />
      </div>
      <div id="gwenMsg" class="muted" style="margin-top:8px"></div>
      <pre id="gwenOut" class="muted">Click "Show auth URL" to fetch Gwen auth URL.</pre>
    </div>

    <div class="card">
      <div class="row">
        <strong>Pairing requests</strong>
        <button id="refresh">Refresh</button>
      </div>
      <div class="row" style="margin-top:10px">
        <input id="pairInstanceId" placeholder="optional: instance id (e.g. user-123; blank = main gateway)" />
      </div>
      <div id="pairingMsg" class="muted" style="margin-top:8px"></div>
      <pre id="pairingOut">Loading…</pre>
      <div class="row" style="margin-top:10px">
        <input id="approveId" placeholder="requestId to approve" />
        <button id="approveBtn">Approve</button>
      </div>
    </div>

    <div class="card">
      <div class="row">
        <strong>Spawn new dashboard (instance)</strong>
        <button id="refreshInst">Refresh</button>
      </div>
      <div class="row" style="margin-top:10px">
        <input id="instId" placeholder="instance id (e.g. user-123)" />
      </div>
      <div class="row" style="margin-top:10px">
        <input id="instToken" placeholder="optional: dashboard/gateway token (leave blank to auto-generate)" />
      </div>
      <div class="row" style="margin-top:10px">
        <input id="instClaude" placeholder="optional: Claude API key (falls back to moltbot config)" />
      </div>
      <div class="row" style="margin-top:10px">
        <input id="instOpenAI" placeholder="optional: OpenAI API key (OPENAI_API_KEY)" />
      </div>
      <div class="row" style="margin-top:10px">
        <input id="instBrave" placeholder="optional: Brave API key (BRAVE_API_KEY)" />
      </div>
      <div class="row" style="margin-top:10px">
        <input id="instS3Key" placeholder="S3 access key (required if using S3; rclone ACCESS_KEY_ID)" />
      </div>
      <div class="row" style="margin-top:10px">
        <input id="instS3Secret" type="password" placeholder="S3 secret key (required if using S3)" />
      </div>
      <div class="row" style="margin-top:10px">
        <input id="instS3Endpoint" placeholder="S3 endpoint (required if using S3; e.g. https://s3.amazonaws.com)" />
      </div>
      <div class="row" style="margin-top:10px">
        <input id="instS3Region" placeholder="S3 region (required if using S3; e.g. us-east-1)" />
      </div>
      <div class="row" style="margin-top:10px">
        <input id="instS3Provider" placeholder="S3 provider (required if using S3; e.g. Other)" />
      </div>
      <div class="row" style="margin-top:10px">
        <button id="createInst">Create</button>
      </div>
      <div id="instMsg" class="muted" style="margin-top:8px"></div>
      <pre id="instOut" class="muted">No instance created yet.</pre>
      <pre id="instList">Loading…</pre>
    </div>

    <div class="card">
      <div class="row">
        <strong>Live logs (WebSocket)</strong>
        <button id="logsConnect">Connect</button>
        <button id="logsClear">Clear</button>
      </div>
      <div class="row" style="margin-top:10px">
        <input id="logsInstanceId" placeholder="instance id (e.g. user-123; blank = main gateway)" />
      </div>
      <div id="logsMsg" class="muted" style="margin-top:8px"></div>
      <div id="termRoot" style="border: 1px solid #374151; border-radius: 8px; overflow: hidden; min-height: 180px;"></div>
    </div>

    <script>
      async function j(url, opts) {
        const r = await fetch(url, Object.assign({ headers: { "content-type": "application/json" } }, opts || {}));
        const t = await r.text();
        let data = null;
        try { data = JSON.parse(t); } catch { data = { ok: false, raw: t }; }
        if (!r.ok) throw data;
        return data;
      }

      async function loadTokenStatus() {
        const res = await j("/api/boltbot/token");
        document.getElementById("tokenStatus").textContent = res.set ? "(set)" : "(not set)";
      }

      async function loadPairing() {
        const out = document.getElementById("pairingOut");
        const msg = document.getElementById("pairingMsg");
        const instInput = document.getElementById("pairInstanceId");
        const instId = instInput ? instInput.value.trim() : "";
        msg.textContent = "";
        try {
          const url = instId ? "/api/boltbot/pairing/requests?instanceId=" + encodeURIComponent(instId) : "/api/boltbot/pairing/requests";
          const res = await j(url);
          out.textContent = JSON.stringify(res.data ?? res.raw ?? res, null, 2);
        } catch (e) {
          msg.textContent = (e && e.error) ? e.error : "failed to load pairing requests";
          msg.className = "err";
          out.textContent = JSON.stringify(e, null, 2);
        }
      }

      document.getElementById("saveToken").onclick = async () => {
        const tok = document.getElementById("tokenInput").value.trim();
        const msg = document.getElementById("tokenMsg");
        msg.className = "muted";
        msg.textContent = "";
        if (!tok) { msg.className = "err"; msg.textContent = "missing token"; return; }
        try {
          const res = await j("/api/boltbot/token", { method: "POST", body: JSON.stringify({ token: tok }) });
          msg.className = "ok";
          msg.textContent = res.restartRequired ? "saved. restart required." : "saved.";
          await loadTokenStatus();
        } catch (e) {
          msg.className = "err";
          msg.textContent = (e && e.error) ? e.error : "failed to save token";
        }
      };

      document.getElementById("restart").onclick = async () => {
        const msg = document.getElementById("tokenMsg");
        msg.className = "muted";
        msg.textContent = "restarting…";
        try {
          await j("/api/boltbot/restart", { method: "POST", body: "{}" });
          msg.className = "ok";
          msg.textContent = "restart triggered";
        } catch (e) {
          msg.className = "err";
          msg.textContent = (e && e.error) ? e.error : "restart failed";
        }
      };

      document.getElementById("refresh").onclick = loadPairing;
      document.getElementById("approveBtn").onclick = async () => {
        const id = document.getElementById("approveId").value.trim();
        const instId = document.getElementById("pairInstanceId").value.trim();
        const msg = document.getElementById("pairingMsg");
        msg.className = "muted";
        msg.textContent = "";
        if (!id) { msg.className = "err"; msg.textContent = "missing requestId"; return; }
        try {
          await j("/api/boltbot/pairing/approve", { method: "POST", body: JSON.stringify({ requestId: id, instanceId: instId || undefined }) });
          msg.className = "ok";
          msg.textContent = "approved (if requestId was valid)";
          await loadPairing();
        } catch (e) {
          msg.className = "err";
          msg.textContent = (e && e.error) ? e.error : "approve failed";
        }
      };

      document.getElementById("gwenShow").onclick = async () => {
        const msg = document.getElementById("gwenMsg");
        const out = document.getElementById("gwenOut");
        const instInput = document.getElementById("gwenInstanceId");
        const instId = instInput ? instInput.value.trim() : "";
        msg.className = "muted";
        msg.textContent = "";
        out.textContent = "";
        try {
          const url = instId ? "/api/gwen/auth-url?instanceId=" + encodeURIComponent(instId) : "/api/gwen/auth-url";
          const res = await j(url);
          if (!res.ok) {
            msg.className = "err";
            msg.textContent = res.error || "gwen auth url not configured";
            return;
          }
          msg.className = "ok";
          msg.textContent = "Use this URL to authenticate your Gwen account.";
          out.textContent = res.authUrl || JSON.stringify(res, null, 2);
        } catch (e) {
          msg.className = "err";
          msg.textContent = (e && e.error) ? e.error : "failed to load Gwen auth URL";
          out.textContent = JSON.stringify(e, null, 2);
        }
      };

      async function loadInstances() {
        const out = document.getElementById("instList");
        try {
          const res = await j("/api/instances/list");
          out.textContent = JSON.stringify(res, null, 2);
        } catch (e) {
          out.textContent = JSON.stringify(e, null, 2);
        }
      }

      document.getElementById("createInst").onclick = async () => {
        const id = document.getElementById("instId").value.trim();
        const token = document.getElementById("instToken").value.trim();
        const claude = document.getElementById("instClaude").value.trim();
        const openai = document.getElementById("instOpenAI").value.trim();
        const brave = document.getElementById("instBrave").value.trim();
        const s3Key = document.getElementById("instS3Key").value.trim();
        const s3Secret = document.getElementById("instS3Secret").value.trim();
        const s3Endpoint = document.getElementById("instS3Endpoint").value.trim();
        const s3Region = document.getElementById("instS3Region").value.trim();
        const s3Provider = document.getElementById("instS3Provider").value.trim();
        const msg = document.getElementById("instMsg");
        const out = document.getElementById("instOut");
        msg.className = "muted";
        msg.textContent = "";
        if (!id) { msg.className = "err"; msg.textContent = "missing instance id"; return; }
        try {
          const body = { id, token, claudeApiKey: claude, openaiApiKey: openai, braveApiKey: brave };
          if (s3Key) body.s3Key = s3Key;
          if (s3Secret) body.s3Secret = s3Secret;
          if (s3Endpoint) body.s3Endpoint = s3Endpoint;
          if (s3Region) body.s3Region = s3Region;
          if (s3Provider) body.s3Provider = s3Provider;
          const res = await j("/api/instances/create", { method: "POST", body: JSON.stringify(body) });
          msg.className = "ok";
          msg.textContent = "created";
          out.textContent = JSON.stringify(res, null, 2);
          await loadInstances();
        } catch (e) {
          msg.className = "err";
          msg.textContent = (e && e.error) ? e.error : "create failed";
          out.textContent = JSON.stringify(e, null, 2);
        }
      };
      document.getElementById("refreshInst").onclick = loadInstances;

      // ---- xterm.js-based live terminal logs ----
      let logsSocket = null;
      let term = null;

      function ensureTerminal() {
        if (term) return term;
        const root = document.getElementById("termRoot");
        if (!root) return null;
        term = new Terminal({
          // --- Animation / Rendering ---
          smoothScrollDuration: 0,    // No smooth scroll — instant updates like a real terminal
          fastScrollModifier: 'alt',  // Hold alt to scroll fast through history
          scrollback: 50000,          // Large scrollback buffer

          // DO NOT set convertEol: true — it converts \n to \r\n which
          // breaks animations that use raw \r for carriage return overwrites
          // (e.g. progress bars). Leave it off (default: false).

          // --- Performance ---
          rescaleOverlappingGlyphs: true,  // Fix glyph overlap for box-drawing chars
          allowTransparency: false,        // Faster rendering when off

          // --- Font ---
          fontFamily: '"Cascadia Code", "Fira Code", "JetBrains Mono", Menlo, monospace',
          fontSize: 14,
          lineHeight: 1.2,
          fontWeight: 'normal',
          fontWeightBold: 'bold',
          letterSpacing: 0,            // 0 keeps box-drawing chars aligned

          // --- Cursor ---
          cursorBlink: false,          // For log viewing, no cursor blink
          cursorStyle: 'block',
          cursorInactiveStyle: 'none', // Hide cursor when not focused

          // --- Behavior ---
          scrollOnUserInput: false,    // Don't jump to bottom on keypress
          altClickMovesCursor: false,  // Read-only viewer, disable this
          rightClickSelectsWord: true, // Easy copy
        });
        term.open(root);
        term.write("Not connected.\r\n");
        return term;
      }

      document.getElementById("logsConnect").onclick = () => {
        const msg = document.getElementById("logsMsg");
        const inp = document.getElementById("logsInstanceId");
        const instId = inp ? inp.value.trim() : "";
        const t = ensureTerminal();
        if (!t) {
          msg.className = "err";
          msg.textContent = "terminal not available";
          return;
        }
        msg.className = "muted";
        msg.textContent = "";

        if (logsSocket) {
          try { logsSocket.close(); } catch {}
          logsSocket = null;
        }

        const proto = location.protocol === "https:" ? "wss" : "ws";
        const qs = instId ? "?instanceId=" + encodeURIComponent(instId) : "";
        const url = proto + "://" + location.host + "/ws/term" + qs;

        logsSocket = new WebSocket(url);
        logsSocket.binaryType = "arraybuffer";

        logsSocket.onopen = () => {
          msg.className = "ok";
          msg.textContent = instId
            ? "connected to terminal for instance " + instId
            : "connected to terminal for main gateway";
          t.clear();
          t.write("Connected.\r\n");
        };
        logsSocket.onmessage = (ev) => {
          if (ev.data instanceof ArrayBuffer) {
            t.write(new Uint8Array(ev.data));
          } else {
            t.write(String(ev.data));
          }
        };
        logsSocket.onerror = () => {
          msg.className = "err";
          msg.textContent = "websocket error";
        };
        logsSocket.onclose = () => {
          msg.className = "muted";
          msg.textContent = "disconnected";
        };
      };

      document.getElementById("logsClear").onclick = () => {
        const t = ensureTerminal();
        if (t) {
          t.clear();
        }
      };

      loadTokenStatus().then(loadPairing).then(loadInstances);
    </script>
  </body>
</html>`

// ---- WebSocket log hub ----

type logHub struct {
	docker    *dockercli.Client
	container string

	mu      sync.Mutex
	clients map[*wsClient]struct{}

	streamCancel context.CancelFunc
}

func newLogHub(d *dockercli.Client, container string) *logHub {
	return &logHub{
		docker:    d,
		container: container,
		clients:   map[*wsClient]struct{}{},
	}
}

func (h *logHub) Add(conn *websocket.Conn) {
	c := &wsClient{
		conn: conn,
		send: make(chan []byte, 256),
		hub:  h,
	}

	h.mu.Lock()
	h.clients[c] = struct{}{}
	needStart := len(h.clients) == 1
	if needStart {
		h.startStreamLocked()
	}
	h.mu.Unlock()

	go c.writeLoop()
	go c.readLoop()
}

func (h *logHub) Remove(c *wsClient) {
	h.mu.Lock()
	if _, ok := h.clients[c]; !ok {
		h.mu.Unlock()
		return
	}
	delete(h.clients, c)
	close(c.send)

	if len(h.clients) == 0 && h.streamCancel != nil {
		h.streamCancel()
		h.streamCancel = nil
	}
	h.mu.Unlock()
}

func (h *logHub) Broadcast(b []byte) {
	h.mu.Lock()
	for c := range h.clients {
		select {
		case c.send <- b:
		default:
			// Drop slow clients.
		}
	}
	h.mu.Unlock()
}

func (h *logHub) Close() {
	h.mu.Lock()
	if h.streamCancel != nil {
		h.streamCancel()
		h.streamCancel = nil
	}
	for c := range h.clients {
		_ = c.conn.Close()
		close(c.send)
		delete(h.clients, c)
	}
	h.mu.Unlock()
}

func (h *logHub) startStreamLocked() {
	// No-op: logs are pushed explicitly via Broadcast by higher-level
	// code (e.g. when running docker exec for a specific instance).
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

type wsClient struct {
	conn *websocket.Conn
	send chan []byte
	hub  *logHub
}

func (c *wsClient) readLoop() {
	defer func() {
		c.hub.Remove(c)
		_ = c.conn.Close()
	}()
	_ = c.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	c.conn.SetPongHandler(func(string) error {
		_ = c.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		return nil
	})
	for {
		_, _, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
	}
}

func (c *wsClient) writeLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer func() {
		ticker.Stop()
		_ = c.conn.Close()
	}()

	for {
		select {
		case msg, ok := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if !ok {
				_ = c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			// Send raw bytes as binary frames so terminal.js/xterm.js clients
			// can render the stream exactly as a real terminal would.
			if err := c.conn.WriteMessage(websocket.BinaryMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
