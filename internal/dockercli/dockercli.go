package dockercli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
)

type Client struct {
	Bin   string
	Debug bool
}

func New() *Client {
	return &Client{Bin: "docker"}
}

type BuildOptions struct {
	ContextDir string
	Tag        string
	Dockerfile string
}

func (c *Client) Build(ctx context.Context, o BuildOptions) error {
	if o.ContextDir == "" {
		return errors.New("docker build: missing ContextDir")
	}
	if o.Tag == "" {
		return errors.New("docker build: missing Tag")
	}
	args := []string{"build", "-t", o.Tag}
	if strings.TrimSpace(o.Dockerfile) != "" {
		args = append(args, "-f", o.Dockerfile)
	}
	args = append(args, o.ContextDir)

	c.debugf("exec: %s", shellJoin(append([]string{c.Bin}, args...)))

	cmd := exec.CommandContext(ctx, c.Bin, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

type RunOptions struct {
	Image      string
	Name       string
	Detach     bool
	AutoRemove bool
	Ports      []string
	Env        map[string]string
	Args       []string
}

func (c *Client) Run(ctx context.Context, o RunOptions) error {
	if o.Image == "" {
		return errors.New("docker run: missing Image")
	}
	if o.Name == "" {
		return errors.New("docker run: missing Name")
	}
	args := []string{"run"}
	if o.Detach {
		args = append(args, "-d")
	}
	if o.AutoRemove {
		args = append(args, "--rm")
	}
	args = append(args, "--name", o.Name)
	for _, p := range o.Ports {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		args = append(args, "-p", p)
	}
	for k, v := range o.Env {
		if strings.TrimSpace(k) == "" {
			continue
		}
		args = append(args, "-e", k+"="+v)
	}
	args = append(args, o.Image)
	args = append(args, o.Args...)

	c.debugf("exec: %s", shellJoin(redactDockerEnvArgs(append([]string{c.Bin}, args...))))

	cmd := exec.CommandContext(ctx, c.Bin, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func (c *Client) Stop(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("docker stop: missing container name")
	}
	c.debugf("exec: %s", shellJoin([]string{c.Bin, "stop", name}))
	cmd := exec.CommandContext(ctx, c.Bin, "stop", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func (c *Client) Remove(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("docker rm: missing container name")
	}
	c.debugf("exec: %s", shellJoin([]string{c.Bin, "rm", "-f", name}))
	cmd := exec.CommandContext(ctx, c.Bin, "rm", "-f", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func (c *Client) Restart(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("docker restart: missing container name")
	}
	c.debugf("exec: %s", shellJoin([]string{c.Bin, "restart", name}))
	cmd := exec.CommandContext(ctx, c.Bin, "restart", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

type ComposeUpOptions struct {
	WorkDir string
	Files   []string
	EnvFile string
	Project string
	Detach  bool
	Build   bool
}

func (c *Client) ComposeUp(ctx context.Context, o ComposeUpOptions) error {
	args := []string{"compose"}
	for _, f := range o.Files {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		args = append(args, "-f", f)
	}
	if strings.TrimSpace(o.EnvFile) != "" {
		args = append(args, "--env-file", o.EnvFile)
	}
	if strings.TrimSpace(o.Project) != "" {
		args = append(args, "-p", o.Project)
	}
	args = append(args, "up")
	if o.Detach {
		args = append(args, "-d")
	}
	if o.Build {
		args = append(args, "--build")
	}

	c.debugf("exec: %s", shellJoin(append([]string{c.Bin}, args...)))
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	if strings.TrimSpace(o.WorkDir) != "" {
		cmd.Dir = o.WorkDir
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

type ComposeRestartOptions struct {
	WorkDir  string
	Files    []string
	EnvFile  string
	Project  string
	Services []string
}

func (c *Client) ComposeRestart(ctx context.Context, o ComposeRestartOptions) error {
	args := []string{"compose"}
	for _, f := range o.Files {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		args = append(args, "-f", f)
	}
	if strings.TrimSpace(o.EnvFile) != "" {
		args = append(args, "--env-file", o.EnvFile)
	}
	if strings.TrimSpace(o.Project) != "" {
		args = append(args, "-p", o.Project)
	}
	args = append(args, "restart")
	args = append(args, o.Services...)

	c.debugf("exec: %s", shellJoin(append([]string{c.Bin}, args...)))
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	if strings.TrimSpace(o.WorkDir) != "" {
		cmd.Dir = o.WorkDir
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

type ComposeDownOptions struct {
	WorkDir string
	Files   []string
	EnvFile string
	Project string
	Volumes bool
}

func (c *Client) ComposeDown(ctx context.Context, o ComposeDownOptions) error {
	args := []string{"compose"}
	for _, f := range o.Files {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		args = append(args, "-f", f)
	}
	if strings.TrimSpace(o.EnvFile) != "" {
		args = append(args, "--env-file", o.EnvFile)
	}
	if strings.TrimSpace(o.Project) != "" {
		args = append(args, "-p", o.Project)
	}
	args = append(args, "down")
	if o.Volumes {
		args = append(args, "-v")
	}

	c.debugf("exec: %s", shellJoin(append([]string{c.Bin}, args...)))
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	if strings.TrimSpace(o.WorkDir) != "" {
		cmd.Dir = o.WorkDir
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

type ComposePSOptions struct {
	WorkDir string
	Files   []string
	EnvFile string
	Project string
}

func (c *Client) ComposePS(ctx context.Context, o ComposePSOptions) ([]byte, error) {
	args := []string{"compose"}
	for _, f := range o.Files {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		args = append(args, "-f", f)
	}
	if strings.TrimSpace(o.EnvFile) != "" {
		args = append(args, "--env-file", o.EnvFile)
	}
	if strings.TrimSpace(o.Project) != "" {
		args = append(args, "-p", o.Project)
	}
	// Prefer JSON if available (newer docker compose).
	args = append(args, "ps", "--format", "json")

	c.debugf("exec: %s", shellJoin(append([]string{c.Bin}, args...)))
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	if strings.TrimSpace(o.WorkDir) != "" {
		cmd.Dir = o.WorkDir
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return out, nil
	}

	// Fallback to plain output.
	fallbackArgs := []string{"compose"}
	for _, f := range o.Files {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		fallbackArgs = append(fallbackArgs, "-f", f)
	}
	if strings.TrimSpace(o.EnvFile) != "" {
		fallbackArgs = append(fallbackArgs, "--env-file", o.EnvFile)
	}
	if strings.TrimSpace(o.Project) != "" {
		fallbackArgs = append(fallbackArgs, "-p", o.Project)
	}
	fallbackArgs = append(fallbackArgs, "ps")

	c.debugf("exec: %s", shellJoin(append([]string{c.Bin}, fallbackArgs...)))
	cmd2 := exec.CommandContext(ctx, c.Bin, fallbackArgs...)
	if strings.TrimSpace(o.WorkDir) != "" {
		cmd2.Dir = o.WorkDir
	}
	out2, err2 := cmd2.CombinedOutput()
	if err2 != nil {
		// Return the original error context, but include fallback output.
		return append(out, []byte("\n\n"+string(out2))...), err
	}
	return out2, nil
}

type ComposeRunOptions struct {
	WorkDir string
	Files   []string
	EnvFile string
	Project string
	Service string
	Rm      bool
	TTY     bool
	Stdin   bool
	Args    []string
}

func (c *Client) ComposeRun(ctx context.Context, o ComposeRunOptions) error {
	if strings.TrimSpace(o.Service) == "" {
		return errors.New("docker compose run: missing service")
	}
	args := []string{"compose"}
	for _, f := range o.Files {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		args = append(args, "-f", f)
	}
	if strings.TrimSpace(o.EnvFile) != "" {
		args = append(args, "--env-file", o.EnvFile)
	}
	if strings.TrimSpace(o.Project) != "" {
		args = append(args, "-p", o.Project)
	}
	args = append(args, "run")
	if o.Rm {
		args = append(args, "--rm")
	}
	// Disable TTY if requested.
	if !o.TTY {
		args = append(args, "-T")
	}
	if o.Stdin {
		args = append(args, "--interactive")
	}
	args = append(args, o.Service)
	args = append(args, o.Args...)

	c.debugf("exec: %s", shellJoin(append([]string{c.Bin}, args...)))
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	if strings.TrimSpace(o.WorkDir) != "" {
		cmd.Dir = o.WorkDir
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

type ExecOptions struct {
	Container string
	TTY       bool
	Stdin     bool
	Args      []string
}

func (c *Client) Exec(ctx context.Context, o ExecOptions) error {
	container := strings.TrimSpace(o.Container)
	if container == "" {
		return errors.New("docker exec: missing container name")
	}
	args := []string{"exec"}
	if o.Stdin {
		args = append(args, "-i")
	}
	if o.TTY {
		args = append(args, "-t")
	}
	args = append(args, container)
	args = append(args, o.Args...)

	c.debugf("exec: %s", shellJoin(append([]string{c.Bin}, args...)))
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

func (c *Client) ExecCombinedOutput(ctx context.Context, o ExecOptions) ([]byte, error) {
	container := strings.TrimSpace(o.Container)
	if container == "" {
		return nil, errors.New("docker exec: missing container name")
	}
	args := []string{"exec"}
	if o.Stdin {
		args = append(args, "-i")
	}
	if o.TTY {
		args = append(args, "-t")
	}
	args = append(args, container)
	args = append(args, o.Args...)

	c.debugf("exec: %s", shellJoin(append([]string{c.Bin}, args...)))
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	if o.Stdin {
		cmd.Stdin = os.Stdin
	}
	return cmd.CombinedOutput()
}

// ExecStream runs "docker exec" and returns a reader that streams the
// combined stdout+stderr output until the command exits.
//
// The caller is responsible for closing the returned ReadCloser.
func (c *Client) ExecStream(ctx context.Context, o ExecOptions) (io.ReadCloser, error) {
	container := strings.TrimSpace(o.Container)
	if container == "" {
		return nil, errors.New("docker exec: missing container name")
	}
	args := []string{"exec"}
	if o.Stdin {
		args = append(args, "-i")
	}
	if o.TTY {
		args = append(args, "-t")
	}
	args = append(args, container)
	args = append(args, o.Args...)

	c.debugf("exec: %s", shellJoin(append([]string{c.Bin}, args...)))
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	if o.Stdin {
		cmd.Stdin = os.Stdin
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}

	pr, pw := io.Pipe()
	var wg sync.WaitGroup
	wg.Add(2)
	copyFn := func(r io.Reader) {
		defer wg.Done()
		_, _ = io.Copy(pw, r)
	}

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, err
	}

	go copyFn(stdout)
	go copyFn(stderr)

	go func() {
		wg.Wait()
		_ = cmd.Wait()
		_ = pw.Close()
	}()

	return &processReadCloser{
		r:   pr,
		cmd: cmd,
	}, nil
}

// ExecResult holds separate stdout and stderr for a docker exec invocation.
type ExecResult struct {
	Stdout []byte
	Stderr []byte
}

// ExecCapture runs "docker exec" and captures stdout and stderr separately.
// This is useful when callers need clean stdout (e.g. JSON) but still want
// access to stderr for error reporting or logging.
func (c *Client) ExecCapture(ctx context.Context, o ExecOptions) (ExecResult, error) {
	container := strings.TrimSpace(o.Container)
	if container == "" {
		return ExecResult{}, errors.New("docker exec: missing container name")
	}
	args := []string{"exec"}
	if o.Stdin {
		args = append(args, "-i")
	}
	if o.TTY {
		args = append(args, "-t")
	}
	args = append(args, container)
	args = append(args, o.Args...)

	c.debugf("exec: %s", shellJoin(append([]string{c.Bin}, args...)))
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	if o.Stdin {
		cmd.Stdin = os.Stdin
	}
	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	err := cmd.Start()
	// Attach stderr text to the error for better diagnostics, but still
	// return clean stdout so callers can parse it (e.g. JSON).
	if err != nil {
		stderrText := strings.TrimSpace(stderrBuf.String())
		if stderrText != "" {
			err = fmt.Errorf("%w: %s", err, stderrText)
		}
	}
	return ExecResult{
		Stdout: stdoutBuf.Bytes(),
		Stderr: stderrBuf.Bytes(),
	}, err
}

type InspectResult struct {
	Exists bool            `json:"exists"`
	Raw    json.RawMessage `json:"raw,omitempty"`
	Error  string          `json:"error,omitempty"`
}

func (c *Client) Inspect(ctx context.Context, name string) (InspectResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return InspectResult{}, errors.New("docker inspect: missing container name")
	}
	c.debugf("exec: %s", shellJoin([]string{c.Bin, "inspect", name}))
	cmd := exec.CommandContext(ctx, c.Bin, "inspect", name)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s := string(out)
		if strings.Contains(strings.ToLower(s), "no such object") ||
			strings.Contains(strings.ToLower(s), "not found") {
			return InspectResult{Exists: false}, nil
		}
		return InspectResult{Exists: false, Error: strings.TrimSpace(s)}, fmt.Errorf("docker inspect failed: %w", err)
	}
	raw := json.RawMessage(bytes.TrimSpace(out))
	return InspectResult{Exists: true, Raw: raw}, nil
}

type LogsOptions struct {
	Follow bool
	Since  string
	Tail   int
}

func (c *Client) Logs(ctx context.Context, name string, o LogsOptions) (io.ReadCloser, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("docker logs: missing container name")
	}
	args := []string{"logs"}
	if o.Follow {
		args = append(args, "-f")
	}
	if strings.TrimSpace(o.Since) != "" {
		args = append(args, "--since", o.Since)
	}
	if o.Tail > 0 {
		args = append(args, "--tail", fmt.Sprintf("%d", o.Tail))
	}
	args = append(args, name)

	c.debugf("exec: %s", shellJoin(append([]string{c.Bin}, args...)))
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}

	pr, pw := io.Pipe()
	var wg sync.WaitGroup
	wg.Add(2)
	copyFn := func(r io.Reader) {
		defer wg.Done()
		_, _ = io.Copy(pw, r)
	}

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, err
	}

	go copyFn(stdout)
	go copyFn(stderr)

	go func() {
		wg.Wait()
		_ = cmd.Wait()
		_ = pw.Close()
	}()

	return &processReadCloser{
		r:   pr,
		cmd: cmd,
	}, nil
}

type processReadCloser struct {
	r   *io.PipeReader
	cmd *exec.Cmd
}

func (p *processReadCloser) Read(b []byte) (int, error) { return p.r.Read(b) }

func (p *processReadCloser) Close() error {
	// Best-effort stop.
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	return p.r.Close()
}

func (c *Client) debugf(format string, args ...any) {
	if !c.Debug {
		return
	}
	fmt.Fprintf(os.Stderr, "[docker] "+format+"\n", args...)
}

func shellJoin(args []string) string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		if a == "" {
			out = append(out, `""`)
			continue
		}
		if strings.ContainsAny(a, " \t\n\"'\\$") {
			out = append(out, fmt.Sprintf("%q", a))
		} else {
			out = append(out, a)
		}
	}
	return strings.Join(out, " ")
}

func redactDockerEnvArgs(args []string) []string {
	// Redact values passed via: -e KEY=VALUE
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		out = append(out, args[i])
		if args[i] == "-e" && i+1 < len(args) {
			ev := args[i+1]
			parts := strings.SplitN(ev, "=", 2)
			if len(parts) == 2 && isSensitiveEnvKey(parts[0]) {
				out = append(out, parts[0]+"=***")
			} else {
				out = append(out, ev)
			}
			i++
		}
	}
	return out
}

func isSensitiveEnvKey(k string) bool {
	k = strings.ToUpper(strings.TrimSpace(k))
	if k == "" {
		return false
	}
	subs := []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "PASS", "AUTH"}
	for _, s := range subs {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}
